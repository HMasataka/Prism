package room

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"

	"github.com/pion/webrtc/v4"
)

// Router performs fan-out RTP forwarding from a single publisher track to
// N subscriber tracks. The interface is N:N-ready; v0.1 validates with 1:1.
type Router struct {
	mu          sync.RWMutex
	senders     map[string]*webrtc.TrackLocalStaticRTP
	ctx         context.Context
	cancel      context.CancelFunc
	PublisherID string // peerID of the publisher that owns this Router
}

// NewRouter creates a Router with a cancellable context derived from parent.
func NewRouter(parent context.Context, publisherID string) *Router {
	ctx, cancel := context.WithCancel(parent)
	return &Router{
		senders:     make(map[string]*webrtc.TrackLocalStaticRTP),
		ctx:         ctx,
		cancel:      cancel,
		PublisherID: publisherID,
	}
}

// AddSender registers a subscriber's TrackLocalStaticRTP under peerID.
func (r *Router) AddSender(peerID string, track *webrtc.TrackLocalStaticRTP) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.senders[peerID] = track
}

// RemoveSender removes the sender associated with peerID.
func (r *Router) RemoveSender(peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.senders, peerID)
}

// WriteRTP writes buf[:n] to all registered senders.
// io.ErrClosedPipe errors are silently ignored; all other errors are logged.
func (r *Router) WriteRTP(buf []byte, n int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for peerID, sender := range r.senders {
		if _, err := sender.Write(buf[:n]); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			slog.Warn("failed to write RTP", "peerID", peerID, "error", err)
		}
	}
}

// ForwardPackets reads RTP packets from remote and fans them out via WriteRTP.
// It exits when the context is cancelled or remote.Read returns an error.
func (r *Router) ForwardPackets(remote *webrtc.TrackRemote) {
	buf := make([]byte, 1400)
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
		r.WriteRTP(buf, n)
	}
}

// Close cancels the Router's context, stopping any ForwardPackets goroutines.
func (r *Router) Close() {
	r.cancel()
}
