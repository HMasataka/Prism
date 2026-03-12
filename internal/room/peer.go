package room

import (
	"context"
	"sync"

	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/pion/webrtc/v4"
)

// Peer represents a single participant in a room.
// It holds a separate PeerConnection for publishing (sending media) and
// subscribing (receiving media), and communicates via a SendMessage callback
// to avoid a direct dependency on the server/WebSocket layer.
type Peer struct {
	ID           string
	PublisherPC  *webrtc.PeerConnection
	SubscriberPC *webrtc.PeerConnection
	// CanPublish indicates whether the peer is allowed to publish media.
	// When auth is disabled it defaults to true.
	CanPublish bool
	// SendMessage is injected by the server layer when creating the Peer.
	// It writes a SignalingMessage to the underlying WebSocket connection.
	SendMessage func(msg signaling.SignalingMessage) error
	ctx         context.Context
	cancel      context.CancelFunc
	// renego serializes subscriber-side renegotiation offers so that
	// concurrent OnDataChannel events do not race on SetLocalDescription.
	renego sync.Mutex
}

// NewPeer creates a Peer with its own cancellable context derived from parent.
func NewPeer(parent context.Context, id string) *Peer {
	ctx, cancel := context.WithCancel(parent)
	return &Peer{
		ID:     id,
		ctx:    ctx,
		cancel: cancel,
	}
}

// Context returns the Peer's context, which is cancelled when Close is called.
func (p *Peer) Context() context.Context {
	return p.ctx
}

// Close cancels the Peer's context and closes both PeerConnections.
func (p *Peer) Close() {
	p.cancel()
	if p.PublisherPC != nil {
		_ = p.PublisherPC.Close()
	}
	if p.SubscriberPC != nil {
		_ = p.SubscriberPC.Close()
	}
}
