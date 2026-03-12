package cascade

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"

	"github.com/HMasataka/Prism/internal/room"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// relaySenderEntry holds a subscriber's local track together with its per-sender
// Rewriter that keeps SequenceNumber and Timestamp continuous.
type relaySenderEntry struct {
	track    *webrtc.TrackLocalStaticRTP
	rewriter *room.Rewriter
}

// RelayRouter fans out RTP packets received from a remote node (via gRPC) to
// local subscribers. It mirrors the fan-out pattern of room.Router but is
// driven by InjectRTP instead of ForwardPackets.
type RelayRouter struct {
	mu              sync.RWMutex
	senders         map[string]*relaySenderEntry
	roomID          string
	trackID         string
	publisherNodeID string
	ctx             context.Context
	cancel          context.CancelFunc
	trackLocal      *webrtc.TrackLocalStaticRTP
	pliForwarder    func(trackID string)
}

// NewRelayRouter creates a RelayRouter with a cancellable context derived from
// parent. roomID, trackID, and publisherNodeID identify the remote track.
func NewRelayRouter(ctx context.Context, roomID, trackID, publisherNodeID string) *RelayRouter {
	derived, cancel := context.WithCancel(ctx)
	return &RelayRouter{
		senders:         make(map[string]*relaySenderEntry),
		roomID:          roomID,
		trackID:         trackID,
		publisherNodeID: publisherNodeID,
		ctx:             derived,
		cancel:          cancel,
	}
}

// SetTrackLocal creates a TrackLocalStaticRTP from codec and stores it.
// Returns the created track.
func (r *RelayRouter) SetTrackLocal(codec webrtc.RTPCodecCapability) *webrtc.TrackLocalStaticRTP {
	track, err := webrtc.NewTrackLocalStaticRTP(codec, r.trackID, r.roomID)
	if err != nil {
		slog.Warn("relay_router: failed to create TrackLocalStaticRTP",
			"trackID", r.trackID, "error", err)
		return nil
	}
	r.mu.Lock()
	r.trackLocal = track
	r.mu.Unlock()
	return track
}

// TrackLocal returns the TrackLocalStaticRTP stored by SetTrackLocal.
// Returns nil if SetTrackLocal has not been called yet.
func (r *RelayRouter) TrackLocal() *webrtc.TrackLocalStaticRTP {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.trackLocal
}

// AddSender registers a subscriber's TrackLocalStaticRTP under peerID.
// A Rewriter is created automatically for each sender.
func (r *RelayRouter) AddSender(peerID string, track *webrtc.TrackLocalStaticRTP) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.senders[peerID] = &relaySenderEntry{
		track:    track,
		rewriter: room.NewRewriter(0),
	}
}

// RemoveSender removes the sender associated with peerID.
func (r *RelayRouter) RemoveSender(peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.senders, peerID)
}

// InjectRTP fans out the provided RTP packet to all registered senders.
// Each sender receives its own copy of the RTP header; the payload slice is
// shared (read-only after cloning). SSRC/SeqNum/Timestamp are rewritten
// per-sender via the sender's Rewriter.
func (r *RelayRouter) InjectRTP(pkt *rtp.Packet) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for peerID, entry := range r.senders {
		clone := *pkt
		entry.rewriter.Rewrite(&clone)
		if err := entry.track.WriteRTP(&clone); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			slog.Warn("relay_router: failed to write RTP",
				"peerID", peerID, "trackID", r.trackID, "error", err)
		}
	}
}

// SetPLIForwarder sets the callback invoked when a PLI should be forwarded
// back to the originating node. fn receives the trackID.
func (r *RelayRouter) SetPLIForwarder(fn func(trackID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pliForwarder = fn
}

// ForwardPLI invokes the registered PLI forwarder, if any.
func (r *RelayRouter) ForwardPLI() {
	r.mu.RLock()
	fn := r.pliForwarder
	trackID := r.trackID
	r.mu.RUnlock()
	if fn != nil {
		fn(trackID)
	}
}

// Close cancels the RelayRouter's context.
func (r *RelayRouter) Close() {
	r.cancel()
}
