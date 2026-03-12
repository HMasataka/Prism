package room

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
)

// Room represents a single conference room.
// It manages Peers and Routers and owns the shared webrtc.API instance.
type Room struct {
	ID      string
	mu      sync.RWMutex
	peers   map[string]*Peer
	routers map[string]*Router // trackID -> Router
	ctx     context.Context
	cancel  context.CancelFunc
	api     *webrtc.API
	cfg     *config.ServerConfig
}

// newMediaEngine creates a MediaEngine with Opus audio only registered.
func newMediaEngine() (*webrtc.MediaEngine, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	return m, nil
}

// newAPI creates a webrtc.API using the given MediaEngine and default interceptors.
func newAPI(m *webrtc.MediaEngine) (*webrtc.API, error) {
	i := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, i); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(i),
	), nil
}

// NewRoom creates a Room with its own cancellable context derived from parentCtx.
func NewRoom(id string, cfg *config.ServerConfig, parentCtx context.Context) (*Room, error) {
	m, err := newMediaEngine()
	if err != nil {
		return nil, err
	}
	api, err := newAPI(m)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parentCtx)
	return &Room{
		ID:      id,
		peers:   make(map[string]*Peer),
		routers: make(map[string]*Router),
		ctx:     ctx,
		cancel:  cancel,
		api:     api,
		cfg:     cfg,
	}, nil
}

// iceServers converts the config ICEServers to webrtc.ICEServer slice.
func (r *Room) iceServers() []webrtc.ICEServer {
	servers := make([]webrtc.ICEServer, 0, len(r.cfg.ICEServers))
	for _, s := range r.cfg.ICEServers {
		servers = append(servers, webrtc.ICEServer{URLs: s.URLs})
	}
	return servers
}

// CreatePublisherPC creates a PeerConnection for the publisher role (recvonly audio).
func (r *Room) CreatePublisherPC(peerID string) (*webrtc.PeerConnection, error) {
	pc, err := r.api.NewPeerConnection(webrtc.Configuration{
		ICEServers: r.iceServers(),
	})
	if err != nil {
		return nil, err
	}
	if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		_ = pc.Close()
		return nil, err
	}
	slog.Info("publisher PC created", "peerID", peerID)
	return pc, nil
}

// CreateSubscriberPC creates a PeerConnection for the subscriber role.
func (r *Room) CreateSubscriberPC(peerID string) (*webrtc.PeerConnection, error) {
	pc, err := r.api.NewPeerConnection(webrtc.Configuration{
		ICEServers: r.iceServers(),
	})
	if err != nil {
		return nil, err
	}
	slog.Info("subscriber PC created", "peerID", peerID)
	return pc, nil
}

// AddPeer adds a Peer to the room. Returns an error if the peerID already exists.
func (r *Room) AddPeer(peer *Peer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.peers[peer.ID]; exists {
		return fmt.Errorf("peer %q already exists in room %q", peer.ID, r.ID)
	}
	r.peers[peer.ID] = peer
	slog.Info("peer added", "roomID", r.ID, "peerID", peer.ID)
	return nil
}

// RemovePeer closes the Peer, removes its Router senders, and removes it from
// the room. If it was the last Peer, the Room context is cancelled.
func (r *Room) RemovePeer(peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	peer, ok := r.peers[peerID]
	if !ok {
		return
	}
	peer.Close()
	delete(r.peers, peerID)
	slog.Info("peer removed", "roomID", r.ID, "peerID", peerID)

	// Remove this peer's sender from all routers and close any routers
	// owned by the departing peer (publisher departure).
	for trackID, router := range r.routers {
		router.RemoveSender(peerID)
		slog.Debug("sender removed from router", "trackID", trackID, "peerID", peerID)
		if router.PublisherID == peerID {
			router.Close()
			delete(r.routers, trackID)
			slog.Debug("router closed and removed", "trackID", trackID, "peerID", peerID)
		}
	}

	if len(r.peers) == 0 {
		slog.Info("last peer left, cancelling room context", "roomID", r.ID)
		r.cancel()
	}
}

// SetupOnTrack registers the OnTrack callback on the Peer's Publisher PC.
// When a track arrives it creates a Router, adds senders to all other Peers,
// sends Subscriber PC offers, and starts the packet forwarding loop.
func (r *Room) SetupOnTrack(peer *Peer) {
	peer.PublisherPC.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		trackID := remote.ID()
		slog.Info("OnTrack received", "roomID", r.ID, "peerID", peer.ID, "trackID", trackID)

		// Step 2: Create a TrackLocalStaticRTP mirroring the remote codec.
		trackLocal, err := webrtc.NewTrackLocalStaticRTP(
			remote.Codec().RTPCodecCapability,
			trackID,
			remote.StreamID(),
		)
		if err != nil {
			slog.Error("failed to create local track", "error", err)
			return
		}

		// Step 3: Create Router and register it.
		router := NewRouter(r.ctx, peer.ID)
		r.mu.Lock()
		r.routers[trackID] = router
		r.mu.Unlock()
		slog.Info("router created", "roomID", r.ID, "trackID", trackID)

		// Step 4: Iterate over other Peers and set up subscription.
		r.mu.RLock()
		otherPeers := make([]*Peer, 0, len(r.peers))
		for id, p := range r.peers {
			if id != peer.ID {
				otherPeers = append(otherPeers, p)
			}
		}
		r.mu.RUnlock()

		for _, other := range otherPeers {
			// Step 4a: Add track to subscriber PC.
			if _, err := other.SubscriberPC.AddTrack(trackLocal); err != nil {
				slog.Error("failed to add track to subscriber PC", "peerID", other.ID, "error", err)
				continue
			}
			// Step 4b: Register sender in Router.
			router.AddSender(other.ID, trackLocal)

			// Step 4c: Create offer from Subscriber PC.
			offer, err := other.SubscriberPC.CreateOffer(nil)
			if err != nil {
				slog.Error("failed to create subscriber offer", "peerID", other.ID, "error", err)
				continue
			}
			if err := other.SubscriberPC.SetLocalDescription(offer); err != nil {
				slog.Error("failed to set local description", "peerID", other.ID, "error", err)
				continue
			}

			// Step 4d: Send offer to the client via SendMessage callback.
			if other.SendMessage != nil {
				payload, _ := json.Marshal(signaling.SDPPayload{
					SDP:    offer.SDP,
					Type:   "offer",
					Target: "subscriber",
				})
				msg := signaling.SignalingMessage{
					Type:    signaling.TypeOffer,
					Payload: payload,
				}
				if err := other.SendMessage(msg); err != nil {
					slog.Error("failed to send subscriber offer", "peerID", other.ID, "error", err)
				}
			}
		}

		// Step 5 & 6: Forward RTP packets via Router (context-aware, stops on cancel or read error).
		go router.ForwardPackets(remote)
	})
}
