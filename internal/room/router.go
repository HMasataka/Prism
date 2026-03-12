package room

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"

	"github.com/HMasataka/Prism/internal/buffer"
	"github.com/HMasataka/Prism/internal/recording"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// senderEntry holds a subscriber's local track together with its per-sender
// Rewriter that keeps SequenceNumber and Timestamp continuous, and a SeqMap
// that enables NACK reverse-lookup from rewritten to original sequence numbers.
type senderEntry struct {
	track    *webrtc.TrackLocalStaticRTP
	rewriter *Rewriter
	seqMap   *buffer.SeqMap
}

// packetFilter decides whether an RTP packet should be forwarded to subscribers.
type packetFilter interface {
	Allow(pkt *rtp.Packet) bool
}

// Router performs fan-out RTP forwarding from a single publisher track to
// N subscriber tracks. The interface is N:N-ready; v0.1 validates with 1:1.
type Router struct {
	mu              sync.RWMutex
	senders         map[string]*senderEntry
	trackLocal      *webrtc.TrackLocalStaticRTP
	ctx             context.Context
	cancel          context.CancelFunc
	PublisherID     string // peerID of the publisher that owns this Router
	buffer          *buffer.RTPBuffer
	filter          packetFilter
	pliCallback     func(uint32)
	nackRateLimit   int
	lastSSRC        uint32 // last observed SSRC from the publisher track
	recordingSink   recording.RecordingSink
	cascadeRelay    func(*rtp.Packet) // optional; called after local fan-out to relay to remote nodes
}

// NewRouter creates a Router with a cancellable context derived from parent.
// bufferSize is the number of slots in the RTP ring buffer.
// nackRateLimit is the maximum number of NACK retransmissions per second.
func NewRouter(parent context.Context, publisherID string, bufferSize int, nackRateLimit int) *Router {
	ctx, cancel := context.WithCancel(parent)
	return &Router{
		senders:       make(map[string]*senderEntry),
		ctx:           ctx,
		cancel:        cancel,
		PublisherID:   publisherID,
		buffer:        buffer.NewRTPBuffer(bufferSize),
		nackRateLimit: nackRateLimit,
	}
}

// SetCascadeRelay sets a callback that is invoked after local fan-out for every
// RTP packet. fn receives the original (un-rewritten) packet. Pass nil to disable.
func (r *Router) SetCascadeRelay(fn func(*rtp.Packet)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cascadeRelay = fn
}

// SetFilter sets a packetFilter on the Router. Pass nil to remove filtering.
// pliCb is called with the track SSRC when the filter signals NeedsPLI.
// It is safe to call SetFilter before ForwardPackets starts.
func (r *Router) SetFilter(f packetFilter, pliCb func(uint32)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filter = f
	r.pliCallback = pliCb
}

// SetRecordingSink sets the RecordingSink that receives a copy of every RTP
// packet forwarded by this Router. Pass nil to disable recording.
func (r *Router) SetRecordingSink(sink recording.RecordingSink) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recordingSink = sink
}

// SetTrackLocal stores the TrackLocalStaticRTP produced by this Router's publisher.
func (r *Router) SetTrackLocal(t *webrtc.TrackLocalStaticRTP) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trackLocal = t
}

// TrackLocal returns the TrackLocalStaticRTP stored by SetTrackLocal.
// Returns nil if SetTrackLocal has not been called yet.
func (r *Router) TrackLocal() *webrtc.TrackLocalStaticRTP {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.trackLocal
}

// LastSSRC returns the most recently observed SSRC from the publisher track.
// Returns 0 if no packet has been forwarded yet.
func (r *Router) LastSSRC() uint32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.lastSSRC
}

// CodecMimeType returns the MIME type of the codec used by this Router's track.
// Returns an empty string if the track has not been set yet.
func (r *Router) CodecMimeType() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.trackLocal == nil {
		return ""
	}
	return r.trackLocal.Codec().MimeType
}

// AddSender registers a subscriber's TrackLocalStaticRTP under peerID.
// A Rewriter and SeqMap are created automatically for each sender.
func (r *Router) AddSender(peerID string, track *webrtc.TrackLocalStaticRTP) {
	r.mu.Lock()
	defer r.mu.Unlock()
	size := r.buffer.Size()
	r.senders[peerID] = &senderEntry{
		track:    track,
		rewriter: NewRewriter(0),
		seqMap:   buffer.NewSeqMap(size),
	}
}

// RemoveSender removes the sender associated with peerID.
func (r *Router) RemoveSender(peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.senders, peerID)
}

// HandleNACK processes a NACK RTCP packet for the given subscriber peerID.
// It looks up the sender's SeqMap to reverse-map rewritten sequence numbers,
// fetches the original packets from the buffer, and retransmits them.
// If 50% or more of the NACK'd packets were not found in the buffer, pliCallback
// is invoked to request a keyframe from the publisher.
// Returns the number of packets retransmitted.
func (r *Router) HandleNACK(peerID string, nack *rtcp.TransportLayerNack) int {
	r.mu.RLock()
	entry, ok := r.senders[peerID]
	pliCb := r.pliCallback
	lastSSRC := r.lastSSRC
	r.mu.RUnlock()
	if !ok {
		return 0
	}
	handler := buffer.NewNACKHandler(r.buffer, entry.seqMap, r.nackRateLimit)
	retransmitted, needsPLI := handler.HandleNACK(nack, func(pkt *rtp.Packet) error {
		return entry.track.WriteRTP(pkt)
	})
	if needsPLI && pliCb != nil {
		pliCb(lastSSRC)
	}
	return retransmitted
}

// writeRTPPacket fans out original to all registered senders. Each sender gets
// its own copy of the RTP header so that per-sender rewriting is independent.
// io.ErrClosedPipe errors are silently ignored; all other errors are logged.
// After local fan-out, the cascadeRelay callback (if set) is invoked with the
// original un-rewritten packet.
func (r *Router) writeRTPPacket(original *rtp.Packet) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for peerID, entry := range r.senders {
		// Copy the header; payload slice is shared (read-only after this point).
		clone := *original
		originalSeq := clone.Header.SequenceNumber
		entry.rewriter.Rewrite(&clone)
		entry.seqMap.Record(originalSeq, clone.Header.SequenceNumber)
		if err := entry.track.WriteRTP(&clone); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			slog.Warn("failed to write RTP", "peerID", peerID, "error", err)
		}
	}
	if r.cascadeRelay != nil {
		r.cascadeRelay(original)
	}
}

// ForwardPackets reads RTP packets from remote and fans them out via writeRTPPacket.
// It exits when the context is cancelled or remote.Read returns an error.
func (r *Router) ForwardPackets(remote *webrtc.TrackRemote) {
	buf := make([]byte, 1500)
	for {
		select {
		case <-r.ctx.Done():
			return
		default:
		}
		n, _, err := remote.Read(buf)
		if err != nil {
			return
		}
		var pkt rtp.Packet
		if err := pkt.Unmarshal(buf[:n]); err != nil {
			slog.Warn("failed to unmarshal RTP packet", "error", err)
			continue
		}
		r.buffer.Store(&pkt)

		// Detect SSRC changes and reset per-sender SeqMaps when the source SSRC changes.
		pktSSRC := pkt.SSRC
		r.mu.Lock()
		if r.lastSSRC == 0 {
			r.lastSSRC = pktSSRC
		} else if r.lastSSRC != pktSSRC {
			slog.Info("router: publisher SSRC changed, resetting seq maps",
				"publisherID", r.PublisherID, "oldSSRC", r.lastSSRC, "newSSRC", pktSSRC)
			r.lastSSRC = pktSSRC
			bufSize := r.buffer.Size()
			for _, entry := range r.senders {
				entry.seqMap = buffer.NewSeqMap(bufSize)
			}
		}
		r.mu.Unlock()

		r.mu.RLock()
		f := r.filter
		pliCb := r.pliCallback
		sink := r.recordingSink
		r.mu.RUnlock()
		if f != nil {
			if pliCb != nil {
				type pliChecker interface {
					NeedsPLI() bool
				}
				if checker, ok := f.(pliChecker); ok && checker.NeedsPLI() {
					pliCb(pkt.SSRC)
				}
			}
			if !f.Allow(&pkt) {
				continue
			}
		}
		if sink != nil {
			sink.WriteRTP(&pkt, remote.Codec().RTPCodecCapability.MimeType)
		}
		r.writeRTPPacket(&pkt)
	}
}

// Close cancels the Router's context, stopping any ForwardPackets goroutines.
func (r *Router) Close() {
	r.cancel()
}
