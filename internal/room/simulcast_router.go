package room

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/HMasataka/Prism/internal/track"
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
	mu          sync.RWMutex
	layerTable  *track.LayerTable
	receivers   map[track.Layer]*layerReceiver
	senders     map[string]*senderEntry
	trackLocal  *webrtc.TrackLocalStaticRTP
	targetLayer track.Layer
	pubPC       *webrtc.PeerConnection // reserved for PLI sending (future use)
	ctx         context.Context
	cancel      context.CancelFunc
	PublisherID string
}

// NewSimulcastRouter creates a SimulcastRouter with a cancellable context
// derived from parent. pubPC is stored for future PLI forwarding.
func NewSimulcastRouter(parent context.Context, publisherID string, pubPC *webrtc.PeerConnection) *SimulcastRouter {
	ctx, cancel := context.WithCancel(parent)
	return &SimulcastRouter{
		layerTable:  track.NewLayerTable(),
		receivers:   make(map[track.Layer]*layerReceiver),
		senders:     make(map[string]*senderEntry),
		targetLayer: track.LayerHigh,
		pubPC:       pubPC,
		ctx:         ctx,
		cancel:      cancel,
		PublisherID: publisherID,
	}
}

// AddLayer registers a new remote track as a simulcast layer. The Layer is
// assigned automatically based on the current number of registered receivers:
// 0 → LayerLow, 1 → LayerMid, 2 → LayerHigh. Returns an error if more than
// three layers are added or if the SSRC/RID is already registered.
func (sr *SimulcastRouter) AddLayer(rid string, remote *webrtc.TrackRemote) error {
	sr.mu.Lock()
	defer sr.mu.Unlock()

	idx := len(sr.receivers)
	layer := track.Layer(idx) // LayerLow=0, LayerMid=1, LayerHigh=2
	ssrc := uint32(remote.SSRC())
	if err := sr.layerTable.Add(rid, ssrc, layer); err != nil {
		return err
	}
	sr.receivers[layer] = &layerReceiver{remote: remote, layer: layer}
	slog.Info("simulcast layer added", "publisherID", sr.PublisherID, "rid", rid, "layer", layer)
	return nil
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

// AddSender registers a subscriber's local track under peerID.
func (sr *SimulcastRouter) AddSender(peerID string, t *webrtc.TrackLocalStaticRTP) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	sr.senders[peerID] = &senderEntry{
		track:    t,
		rewriter: NewRewriter(0),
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
			// SSRC not yet registered; discard.
			continue
		}

		if packetLayer != targetLayer {
			continue
		}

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
		entry.rewriter.Rewrite(&clone)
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

// Close cancels the SimulcastRouter's context, stopping any ForwardPackets
// goroutines.
func (sr *SimulcastRouter) Close() {
	sr.cancel()
}
