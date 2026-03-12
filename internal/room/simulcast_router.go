package room

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/HMasataka/Prism/internal/buffer"
	"github.com/HMasataka/Prism/internal/bwe"
	"github.com/HMasataka/Prism/internal/recording"
	"github.com/HMasataka/Prism/internal/track"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// layerReceiver pairs a remote track with its assigned simulcast layer.
type layerReceiver struct {
	remote *webrtc.TrackRemote
	layer  track.Layer
}

// SimulcastRouter forwards RTP packets from one simulcast layer to N
// subscriber tracks. Only packets whose layer matches targetLayer are
// forwarded; all others are discarded.
type SimulcastRouter struct {
	mu              sync.RWMutex
	layerTable      *track.LayerTable
	receivers       map[track.Layer]*layerReceiver
	senders         map[string]*senderEntry
	trackLocal      *webrtc.TrackLocalStaticRTP
	targetLayer     track.Layer
	pubPC           *webrtc.PeerConnection // publisher PC used to send PLI/FIR RTCP
	ctx             context.Context
	cancel          context.CancelFunc
	PublisherID     string
	buffer          *buffer.RTPBuffer
	nackRateLimit   int
	lastReceived    map[track.Layer]time.Time
	layerSelector   *bwe.LayerSelector
	bitrateProbe    *bwe.BitrateProbe
	recordingSink   recording.RecordingSink
}

// NewSimulcastRouter creates a SimulcastRouter with a cancellable context
// derived from parent. pubPC is stored for future PLI forwarding.
// bufferSize is the number of slots in the RTP ring buffer.
// nackRateLimit is the maximum number of NACK retransmissions per second.
// bweEnabled and bweCfg control whether BWE-based layer selection is active.
func NewSimulcastRouter(parent context.Context, publisherID string, pubPC *webrtc.PeerConnection, bufferSize int, nackRateLimit int, bweEnabled bool, bweCfg config.BWEConfig) *SimulcastRouter {
	ctx, cancel := context.WithCancel(parent)
	sr := &SimulcastRouter{
		layerTable:    track.NewLayerTable(),
		receivers:     make(map[track.Layer]*layerReceiver),
		senders:       make(map[string]*senderEntry),
		targetLayer:   track.LayerHigh,
		pubPC:         pubPC,
		ctx:           ctx,
		cancel:        cancel,
		PublisherID:   publisherID,
		buffer:        buffer.NewRTPBuffer(bufferSize),
		nackRateLimit: nackRateLimit,
		lastReceived:  make(map[track.Layer]time.Time),
	}
	if bweEnabled {
		lsCfg := bwe.LayerSelectorConfig{
			HysteresisUp:    bweCfg.HysteresisUp,
			HysteresisDown:  bweCfg.HysteresisDown,
			MinHoldDuration: bweCfg.MinHoldDuration,
		}
		sr.layerSelector = bwe.NewLayerSelector(lsCfg)
		sr.bitrateProbe = bwe.NewBitrateProbe(bweCfg.ProbeWindow)
	}
	go sr.monitorLayerHealth()
	return sr
}

// AddLayer registers a new remote track as a simulcast layer. The Layer is
// assigned automatically based on the current number of registered receivers:
// 0 → LayerLow, 1 → LayerMid, 2 → LayerHigh. Returns an error if more than
// three layers are added. If the RID already exists, UpdateSSRC is called to
// remap the SSRC without allocating a new layer slot.
func (sr *SimulcastRouter) AddLayer(rid string, remote *webrtc.TrackRemote) error {
	sr.mu.Lock()
	defer sr.mu.Unlock()

	ssrc := uint32(remote.SSRC())

	// If the RID is already registered, update its SSRC instead of adding a new layer.
	if _, ok := sr.layerTable.LayerForRID(rid); ok {
		if err := sr.layerTable.UpdateSSRC(rid, ssrc); err != nil {
			return err
		}
		slog.Info("simulcast layer SSRC updated", "publisherID", sr.PublisherID, "rid", rid, "newSSRC", ssrc)
		return nil
	}

	idx := len(sr.receivers)
	layer := track.Layer(idx) // LayerLow=0, LayerMid=1, LayerHigh=2
	if err := sr.layerTable.Add(rid, ssrc, layer); err != nil {
		return err
	}
	sr.receivers[layer] = &layerReceiver{remote: remote, layer: layer}
	slog.Info("simulcast layer added", "publisherID", sr.PublisherID, "rid", rid, "layer", layer)
	return nil
}

// SetRecordingSink sets the RecordingSink that receives a copy of every High
// layer RTP packet forwarded by this SimulcastRouter. Pass nil to disable recording.
func (sr *SimulcastRouter) SetRecordingSink(sink recording.RecordingSink) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	sr.recordingSink = sink
}

// SetTrackLocal stores the TrackLocalStaticRTP used to distribute RTP to
// subscribers.
func (sr *SimulcastRouter) SetTrackLocal(t *webrtc.TrackLocalStaticRTP) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	sr.trackLocal = t
}

// TrackLocal returns the stored TrackLocalStaticRTP, or nil if not set.
func (sr *SimulcastRouter) TrackLocal() *webrtc.TrackLocalStaticRTP {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	return sr.trackLocal
}

// CodecMimeType returns the MIME type of the codec used by this SimulcastRouter's track.
// Returns an empty string if the track has not been set yet.
func (sr *SimulcastRouter) CodecMimeType() string {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	if sr.trackLocal == nil {
		return ""
	}
	return sr.trackLocal.Codec().MimeType
}

// AddSender registers a subscriber's local track under peerID.
// A Rewriter and SeqMap are created automatically for each sender.
func (sr *SimulcastRouter) AddSender(peerID string, t *webrtc.TrackLocalStaticRTP) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	size := sr.buffer.Size()
	sr.senders[peerID] = &senderEntry{
		track:    t,
		rewriter: NewRewriter(0),
		seqMap:   buffer.NewSeqMap(size),
	}
}

// RemoveSender removes the sender associated with peerID.
func (sr *SimulcastRouter) RemoveSender(peerID string) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	delete(sr.senders, peerID)
}

// SetTargetLayer changes the forwarding layer. Only packets from the new
// layer will be forwarded after this call returns.
func (sr *SimulcastRouter) SetTargetLayer(l track.Layer) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	sr.targetLayer = l
}

// HandleNACK processes a NACK RTCP packet for the given subscriber peerID.
// If 50% or more of the NACK'd packets were not found in the buffer, a PLI is
// sent to the publisher to request a keyframe.
// Returns the number of packets retransmitted.
func (sr *SimulcastRouter) HandleNACK(peerID string, nack *rtcp.TransportLayerNack) int {
	sr.mu.RLock()
	entry, ok := sr.senders[peerID]
	targetLayer := sr.targetLayer
	sr.mu.RUnlock()
	if !ok {
		return 0
	}
	handler := buffer.NewNACKHandler(sr.buffer, entry.seqMap, sr.nackRateLimit)
	retransmitted, needsPLI := handler.HandleNACK(nack, func(pkt *rtp.Packet) error {
		return entry.track.WriteRTP(pkt)
	})
	if needsPLI && sr.pubPC != nil {
		ssrc, ok := sr.layerTable.SSRCForLayer(targetLayer)
		if ok {
			pli := &rtcp.PictureLossIndication{MediaSSRC: ssrc}
			if err := sr.pubPC.WriteRTCP([]rtcp.Packet{pli}); err != nil {
				slog.Warn("simulcast: failed to send PLI on buffer miss", "ssrc", ssrc, "error", err)
			}
		}
	}
	return retransmitted
}

// ForwardPackets reads RTP packets from remote and forwards them to all
// registered senders when the packet's layer matches targetLayer. It exits
// when the context is cancelled or remote.Read returns an error.
func (sr *SimulcastRouter) ForwardPackets(remote *webrtc.TrackRemote) {
	buf := make([]byte, 1500)
	for {
		select {
		case <-sr.ctx.Done():
			return
		default:
		}

		n, _, err := remote.Read(buf)
		if err != nil {
			return
		}

		var pkt rtp.Packet
		if err := pkt.Unmarshal(buf[:n]); err != nil {
			slog.Warn("simulcast: failed to unmarshal RTP packet", "error", err)
			continue
		}

		sr.mu.RLock()
		targetLayer := sr.targetLayer
		sr.mu.RUnlock()

		ssrc := uint32(remote.SSRC())
		packetLayer, ok := sr.layerTable.LayerForSSRC(ssrc)
		if !ok {
			// SSRC not registered; attempt to remap via RID.
			rid := remote.RID()
			if rid == "" {
				continue
			}
			if err := sr.layerTable.UpdateSSRC(rid, ssrc); err != nil {
				slog.Warn("simulcast: SSRC remap failed", "rid", rid, "ssrc", ssrc, "error", err)
				continue
			}
			slog.Info("simulcast: SSRC remapped", "rid", rid, "ssrc", ssrc)
			packetLayer, ok = sr.layerTable.LayerForSSRC(ssrc)
			if !ok {
				continue
			}
		}

		// Update lastReceived for this layer.
		sr.mu.Lock()
		sr.lastReceived[packetLayer] = time.Now()
		sr.mu.Unlock()

		// Record packet for BWE bitrate measurement (before targetLayer filter).
		if sr.bitrateProbe != nil {
			sr.bitrateProbe.RecordPacket(packetLayer, n)
		}

		// Forward High layer packets to the recording sink before targetLayer filter.
		if packetLayer == track.LayerHigh {
			sr.mu.RLock()
			sink := sr.recordingSink
			sr.mu.RUnlock()
			if sink != nil {
				sink.WriteRTP(&pkt, remote.Codec().RTPCodecCapability.MimeType)
			}
		}

		if packetLayer != targetLayer {
			continue
		}

		sr.buffer.Store(&pkt)
		sr.writeRTPPacket(&pkt)
	}
}

// writeRTPPacket fans out the packet to all registered senders, rewriting
// per-sender sequence numbers and timestamps. Mirrors Router.writeRTPPacket.
func (sr *SimulcastRouter) writeRTPPacket(original *rtp.Packet) {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	for peerID, entry := range sr.senders {
		clone := *original
		originalSeq := clone.Header.SequenceNumber
		entry.rewriter.Rewrite(&clone)
		entry.seqMap.Record(originalSeq, clone.Header.SequenceNumber)
		if err := entry.track.WriteRTP(&clone); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			slog.Warn("simulcast: failed to write RTP", "peerID", peerID, "error", err)
		}
	}
}

// SwitchLayer atomically switches the forwarding layer to newLayer. It
// notifies all sender Rewriters so timestamps remain continuous, updates
// targetLayer, and sends a PLI to the new layer's SSRC to request a keyframe.
func (sr *SimulcastRouter) SwitchLayer(newLayer track.Layer) error {
	sr.mu.Lock()
	defer sr.mu.Unlock()

	if newLayer == sr.targetLayer {
		return nil
	}

	newSSRC, ok := sr.layerTable.SSRCForLayer(newLayer)
	if !ok {
		return fmt.Errorf("layer %d not available", newLayer)
	}

	// 1. 各 sender の Rewriter にレイヤー切替を通知
	for _, entry := range sr.senders {
		entry.rewriter.SwitchLayer()
	}

	// 2. targetLayer を更新
	sr.targetLayer = newLayer

	// 3. 新レイヤーの SSRC に PLI を送信
	if sr.pubPC != nil {
		pli := &rtcp.PictureLossIndication{MediaSSRC: newSSRC}
		if err := sr.pubPC.WriteRTCP([]rtcp.Packet{pli}); err != nil {
			slog.Warn("failed to send PLI", "ssrc", newSSRC, "error", err)
		}
	}

	return nil
}

// monitorLayerHealth runs in a goroutine and checks every second whether the
// targetLayer has received a packet within the last 3 seconds. If not, it
// calls fallbackLayer to switch to the best available layer.
func (sr *SimulcastRouter) monitorLayerHealth() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-sr.ctx.Done():
			return
		case <-ticker.C:
			sr.mu.RLock()
			targetLayer := sr.targetLayer
			lastSeen, ok := sr.lastReceived[targetLayer]
			sr.mu.RUnlock()
			if ok && time.Since(lastSeen) > 3*time.Second {
				slog.Warn("simulcast: target layer disappeared, falling back",
					"publisherID", sr.PublisherID, "targetLayer", targetLayer)
				sr.fallbackLayer()
			}
		}
	}
}

// fallbackLayer selects the highest layer whose lastReceived timestamp is
// within 3 seconds and switches to it. If no layer qualifies, nothing happens.
// A recovered layer does not auto-restore targetLayer; an explicit SwitchLayer
// call is required.
func (sr *SimulcastRouter) fallbackLayer() {
	sr.mu.Lock()
	defer sr.mu.Unlock()

	now := time.Now()
	best := track.Layer(-1)
	for layer := track.LayerHigh; layer >= track.LayerLow; layer-- {
		if _, exists := sr.receivers[layer]; !exists {
			continue
		}
		lastSeen, ok := sr.lastReceived[layer]
		if ok && now.Sub(lastSeen) <= 3*time.Second {
			best = layer
			break
		}
	}

	if best < 0 || best == sr.targetLayer {
		return
	}

	// Notify senders of layer switch.
	for _, entry := range sr.senders {
		entry.rewriter.SwitchLayer()
	}

	slog.Info("simulcast: fallback layer selected",
		"publisherID", sr.PublisherID, "from", sr.targetLayer, "to", best)
	sr.targetLayer = best
	if sr.layerSelector != nil {
		sr.layerSelector.NotifyFallback(best)
	}

	// Send PLI to the fallback layer's SSRC if available.
	if sr.pubPC != nil {
		if newSSRC, ok := sr.layerTable.SSRCForLayer(best); ok {
			pli := &rtcp.PictureLossIndication{MediaSSRC: newSSRC}
			if err := sr.pubPC.WriteRTCP([]rtcp.Packet{pli}); err != nil {
				slog.Warn("simulcast: failed to send PLI on fallback", "ssrc", newSSRC, "error", err)
			}
		}
	}
}

// Close cancels the SimulcastRouter's context, stopping any ForwardPackets
// goroutines.
func (sr *SimulcastRouter) Close() {
	sr.cancel()
}

// BitrateProbe returns the BitrateProbe for this router, or nil if BWE is disabled.
func (sr *SimulcastRouter) BitrateProbe() *bwe.BitrateProbe {
	return sr.bitrateProbe
}

// LayerSelector returns the LayerSelector for this router, or nil if BWE is disabled.
func (sr *SimulcastRouter) LayerSelector() *bwe.LayerSelector {
	return sr.layerSelector
}
