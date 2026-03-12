package cascade

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	cascadev1 "github.com/HMasataka/Prism/api/proto/cascade/v1"
	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/google/uuid"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// RoomManagerIface is the interface CascadeManager uses to interact with the
// room layer. Using an interface avoids importing internal/room directly in
// types that room itself imports (no circular dependency).
type RoomManagerIface interface {
	FindRoom(roomID string) (*room.Room, bool)
	GetOrCreate(roomID string) (*room.Room, error)
}

// CascadeManager orchestrates the cascade relay: it starts a gRPC server to
// accept inbound relay streams from remote nodes and manages outbound
// CascadePeer connections to each peer listed in cfg.PeerURLs.
//
// CascadeManager implements room.CascadeNotifier so it can be registered on
// a RoomManager to be notified of local track events.
type CascadeManager struct {
	mu          sync.RWMutex
	peers       map[string]*CascadePeer // nodeAddr -> CascadePeer
	cfg         *config.CascadeConfig
	roomManager RoomManagerIface
	nodeID      string
	ctx         context.Context
	cancel      context.CancelFunc
	grpcServer  *grpc.Server

	cascadev1.UnimplementedCascadeServiceServer
}

// NewCascadeManager creates a CascadeManager. Call Start to begin accepting and
// creating cascade connections.
func NewCascadeManager(cfg *config.CascadeConfig, rm RoomManagerIface) *CascadeManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &CascadeManager{
		peers:       make(map[string]*CascadePeer),
		cfg:         cfg,
		roomManager: rm,
		nodeID:      uuid.New().String(),
		ctx:         ctx,
		cancel:      cancel,
	}
}

// Start launches the cascade gRPC server on cfg.ListenAddr and initiates
// outbound connections to all addresses in cfg.PeerURLs.
// It returns an error if SharedSecret is not configured, or if the gRPC
// listener cannot be created.
// Outbound peer connections are attempted asynchronously.
func (m *CascadeManager) Start(ctx context.Context) error {
	if m.cfg.SharedSecret == "" {
		return fmt.Errorf("cascade: SharedSecret must be configured when cascade is enabled")
	}

	if m.cfg.ListenAddr != "" {
		lis, err := net.Listen("tcp", m.cfg.ListenAddr)
		if err != nil {
			return fmt.Errorf("cascade: listen on %s: %w", m.cfg.ListenAddr, err)
		}

		m.grpcServer = grpc.NewServer(
			grpc.StreamInterceptor(CascadeAuthStreamInterceptor(m.cfg.SharedSecret)),
		)
		cascadev1.RegisterCascadeServiceServer(m.grpcServer, m)

		go func() {
			slog.Info("cascade gRPC server starting", "addr", m.cfg.ListenAddr)
			if err := m.grpcServer.Serve(lis); err != nil {
				slog.Warn("cascade gRPC server stopped", "error", err)
			}
		}()
	}

	// Connect to each peer.
	for _, addr := range m.cfg.PeerURLs {
		addr := addr
		go m.connectPeer(addr)
	}

	return nil
}

// Stop closes all CascadePeer connections and forcefully stops the gRPC server.
func (m *CascadeManager) Stop() {
	m.cancel()

	m.mu.Lock()
	peers := make([]*CascadePeer, 0, len(m.peers))
	for _, p := range m.peers {
		peers = append(peers, p)
	}
	m.mu.Unlock()

	for _, p := range peers {
		p.Close()
	}

	if m.grpcServer != nil {
		m.grpcServer.Stop()
	}
}

// connectPeer dials addr with exponential backoff retries. Called in a goroutine.
// It stops retrying when m.ctx is cancelled.
func (m *CascadeManager) connectPeer(addr string) {
	backoff := m.cfg.ReconnectBackoff
	for {
		err := m.attemptConnect(addr)
		if err == nil {
			return
		}
		slog.Warn("cascade: peer connection failed, retrying", "addr", addr, "backoff", backoff, "error", err)
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, m.cfg.MaxReconnectBackoff)
	}
}

// attemptConnect performs a single connection attempt to addr.
func (m *CascadeManager) attemptConnect(addr string) error {
	creds := credentials.PerRPCCredentials(&CascadeCredentials{Secret: m.cfg.SharedSecret})

	peer := NewCascadePeer(addr, m.cfg)
	peer.SetNodeID(m.nodeID)
	peer.OnRTPPacket = m.handleRTPPacket
	peer.OnRTCPFeedback = m.handleRTCPFeedback
	peer.OnRoomSync = func(sync *cascadev1.RoomSync) { m.handleRoomSync(peer, sync) }
	peer.OnHeartbeat = m.handleHeartbeat

	if err := peer.Connect(m.ctx, creds); err != nil {
		return err
	}

	peer.StartHeartbeat(m.ctx, m.cfg.HeartbeatInterval)

	m.mu.Lock()
	m.peers[addr] = peer
	m.mu.Unlock()

	slog.Info("cascade peer connected", "addr", addr)
	return nil
}

// Relay implements cascadev1.CascadeServiceServer. It is called for each
// inbound cascade stream from a remote node.
func (m *CascadeManager) Relay(srv cascadev1.CascadeService_RelayServer) error {
	slog.Info("cascade: inbound relay stream accepted")
	for {
		msg, err := srv.Recv()
		if err != nil {
			slog.Debug("cascade: inbound relay stream closed", "error", err)
			return err
		}
		switch payload := msg.Payload.(type) {
		case *cascadev1.CascadeMessage_RtpPacket:
			m.handleRTPPacket(payload.RtpPacket)
		case *cascadev1.CascadeMessage_RtcpFeedback:
			m.handleRTCPFeedback(payload.RtcpFeedback)
		case *cascadev1.CascadeMessage_RoomSync:
			m.handleRoomSync(nil, payload.RoomSync)
		case *cascadev1.CascadeMessage_Heartbeat:
			m.handleHeartbeat(payload.Heartbeat)
		default:
			slog.Warn("cascade: unknown message type in inbound relay")
		}
	}
}

// handleRTPPacket routes an incoming RTP packet to the local RelayRouter.
func (m *CascadeManager) handleRTPPacket(pkt *cascadev1.RTPPacket) {
	r, ok := m.roomManager.FindRoom(pkt.GetRoomId())
	if !ok {
		return
	}

	// Build the key used when the RelayRouter was registered.
	key := pkt.GetTrackId()

	r.GetRemoteRouter(key, func(rr room.RemoteRouter) {
		if rr == nil {
			return
		}
		rtpPkt := &rtp.Packet{}
		rtpPkt.SSRC = pkt.GetSsrc()
		rtpPkt.SequenceNumber = uint16(pkt.GetSequenceNumber())
		rtpPkt.Timestamp = pkt.GetTimestamp()
		rtpPkt.Payload = pkt.GetPayload()
		rtpPkt.PayloadType = 96 // default; actual PT is set by TrackLocalStaticRTP
		rr.InjectRTP(rtpPkt)
	})
}

// handleRTCPFeedback handles PLI/FIR feedback from a remote subscriber by
// forwarding it to the local publisher that owns the track.
func (m *CascadeManager) handleRTCPFeedback(fb *cascadev1.RTCPFeedback) {
	slog.Debug("cascade: received RTCP feedback",
		"roomID", fb.GetRoomId(),
		"trackID", fb.GetTrackId(),
		"type", fb.GetFeedbackType())

	r, ok := m.roomManager.FindRoom(fb.GetRoomId())
	if !ok || r == nil {
		return
	}
	r.ForwardPLIToPublisher(fb.GetTrackId())
}

// handleRoomSync processes room synchronization events from a remote node.
func (m *CascadeManager) handleRoomSync(peer *CascadePeer, sync *cascadev1.RoomSync) {
	roomID := sync.GetRoomId()
	slog.Info("cascade: handleRoomSync", "roomID", roomID, "syncType", sync.GetSyncType())

	switch sync.GetSyncType() {
	case cascadev1.SyncType_SYNC_TYPE_TRACK_ADDED:
		r, err := m.roomManager.GetOrCreate(roomID)
		if err != nil {
			slog.Error("cascade: handleRoomSync GetOrCreate failed", "roomID", roomID, "error", err)
			return
		}
		if r == nil {
			slog.Warn("cascade: handleRoomSync TRACK_ADDED: room is nil", "roomID", roomID)
			return
		}
		for _, ti := range sync.GetTracks() {
			m.addRemoteTrack(r, ti)
		}

	case cascadev1.SyncType_SYNC_TYPE_TRACK_REMOVED:
		r, ok := m.roomManager.FindRoom(roomID)
		if !ok || r == nil {
			return
		}
		for _, ti := range sync.GetTracks() {
			r.RemoveRemoteRouter(ti.GetTrackId())
		}

	case cascadev1.SyncType_SYNC_TYPE_FULL_STATE:
		r, err := m.roomManager.GetOrCreate(roomID)
		if err != nil {
			slog.Error("cascade: handleRoomSync FULL_STATE GetOrCreate failed", "roomID", roomID, "error", err)
			return
		}
		if r == nil {
			slog.Warn("cascade: handleRoomSync FULL_STATE: room is nil", "roomID", roomID)
			return
		}
		// Build set of known remote track IDs.
		incoming := make(map[string]*cascadev1.TrackInfo, len(sync.GetTracks()))
		for _, ti := range sync.GetTracks() {
			incoming[ti.GetTrackId()] = ti
		}
		// Add missing tracks.
		existing := r.RemoteRouterKeys()
		existingSet := make(map[string]struct{}, len(existing))
		for _, k := range existing {
			existingSet[k] = struct{}{}
		}
		for trackID, ti := range incoming {
			if _, found := existingSet[trackID]; !found {
				m.addRemoteTrack(r, ti)
			}
		}
		// Remove surplus tracks.
		for _, k := range existing {
			if _, found := incoming[k]; !found {
				r.RemoveRemoteRouter(k)
			}
		}
	}
}

// addRemoteTrack creates a RelayRouter for the given TrackInfo and registers it
// on the room.
func (m *CascadeManager) addRemoteTrack(r *room.Room, ti *cascadev1.TrackInfo) {
	codec := ti.GetCodec()
	rr := NewRelayRouter(m.ctx, r.ID, ti.GetTrackId(), ti.GetPeerId())
	rr.SetTrackLocal(webrtc.RTPCodecCapability{MimeType: codec, ClockRate: clockRateForCodec(codec)})
	rr.SetPLIForwarder(func(trackID string) {
		m.broadcast(&cascadev1.CascadeMessage{
			Payload: &cascadev1.CascadeMessage_RtcpFeedback{
				RtcpFeedback: &cascadev1.RTCPFeedback{
					RoomId:       r.ID,
					TrackId:      trackID,
					FeedbackType: cascadev1.FeedbackType_FEEDBACK_TYPE_PLI,
				},
			},
		})
	})
	r.AddRemoteRouter(ti.GetTrackId(), rr)
}

// handleHeartbeat processes a heartbeat from a remote node.
func (m *CascadeManager) handleHeartbeat(hb *cascadev1.Heartbeat) {
	slog.Debug("cascade: received heartbeat", "nodeID", hb.GetNodeId(), "ts", hb.GetTimestamp())
}

// BroadcastTrackAdded implements room.CascadeNotifier.
func (m *CascadeManager) BroadcastTrackAdded(roomID string, trackInfo room.TrackMeta) {
	msg := &cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_RoomSync{
			RoomSync: &cascadev1.RoomSync{
				RoomId:   roomID,
				SyncType: cascadev1.SyncType_SYNC_TYPE_TRACK_ADDED,
				Tracks: []*cascadev1.TrackInfo{
					{
						TrackId:  trackInfo.TrackID,
						StreamId: trackInfo.StreamID,
						Codec:    trackInfo.Codec,
						PeerId:   trackInfo.PeerID,
					},
				},
			},
		},
	}
	m.broadcast(msg)
}

// BroadcastTrackRemoved implements room.CascadeNotifier.
func (m *CascadeManager) BroadcastTrackRemoved(roomID, trackID string) {
	msg := &cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_RoomSync{
			RoomSync: &cascadev1.RoomSync{
				RoomId:   roomID,
				SyncType: cascadev1.SyncType_SYNC_TYPE_TRACK_REMOVED,
				Tracks: []*cascadev1.TrackInfo{
					{TrackId: trackID},
				},
			},
		},
	}
	m.broadcast(msg)
}

// RelayRTP implements room.CascadeNotifier.
func (m *CascadeManager) RelayRTP(roomID, trackID, codec string, pkt *rtp.Packet) {
	msg := &cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_RtpPacket{
			RtpPacket: &cascadev1.RTPPacket{
				RoomId:         roomID,
				TrackId:        trackID,
				Codec:          codec,
				Payload:        pkt.Payload,
				Ssrc:           pkt.SSRC,
				SequenceNumber: uint32(pkt.SequenceNumber),
				Timestamp:      pkt.Timestamp,
			},
		},
	}
	m.broadcast(msg)
}

// ForwardRTCPFeedback sends RTCP feedback to all cascade peers.
func (m *CascadeManager) ForwardRTCPFeedback(roomID, trackID string, feedbackType cascadev1.FeedbackType, mediaSSRC uint32) {
	msg := &cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_RtcpFeedback{
			RtcpFeedback: &cascadev1.RTCPFeedback{
				RoomId:       roomID,
				TrackId:      trackID,
				FeedbackType: feedbackType,
				MediaSsrc:    mediaSSRC,
			},
		},
	}
	m.broadcast(msg)
}

// broadcast sends msg to all registered CascadePeers.
func (m *CascadeManager) broadcast(msg *cascadev1.CascadeMessage) {
	m.mu.RLock()
	peers := make([]*CascadePeer, 0, len(m.peers))
	for _, p := range m.peers {
		peers = append(peers, p)
	}
	m.mu.RUnlock()
	for _, p := range peers {
		p.Send(msg)
	}
}

// clockRateForCodec returns the RTP clock rate for common codec MIME types.
func clockRateForCodec(mimeType string) uint32 {
	switch mimeType {
	case webrtc.MimeTypeOpus:
		return 48000
	default:
		return 90000
	}
}
