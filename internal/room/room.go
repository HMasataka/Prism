package room

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/HMasataka/Prism/internal/bwe"
	"github.com/HMasataka/Prism/internal/codec/av1"
	"github.com/HMasataka/Prism/internal/codec/vp9"
	"github.com/HMasataka/Prism/internal/datachannel"
	"github.com/HMasataka/Prism/internal/recording"
	rtcphandler "github.com/HMasataka/Prism/internal/rtcp"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/internal/track"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// nackRouter is the common interface for Router and SimulcastRouter NACK handling.
type nackRouter interface {
	HandleNACK(peerID string, nack *rtcp.TransportLayerNack) int
}

// RemoteRouter is the interface satisfied by cascade.RelayRouter.
// Defined here to avoid circular imports between internal/room and internal/cascade.
type RemoteRouter interface {
	InjectRTP(pkt *rtp.Packet)
	AddSender(peerID string, track *webrtc.TrackLocalStaticRTP)
	RemoveSender(peerID string)
	TrackLocal() *webrtc.TrackLocalStaticRTP
	Close()
}

// TrackMeta holds metadata about a track for cascade synchronization.
type TrackMeta struct {
	TrackID  string
	StreamID string
	Codec    string
	PeerID   string
}

// CascadeNotifier is implemented by cascade.CascadeManager and allows Room to
// notify remote nodes of track lifecycle events without importing internal/cascade.
type CascadeNotifier interface {
	BroadcastTrackAdded(roomID string, trackInfo TrackMeta)
	BroadcastTrackRemoved(roomID, trackID string)
	RelayRTP(roomID, trackID, codec string, pkt *rtp.Packet)
}

// audioMixerIntf is the interface satisfied by audio.Mixer (audiomix build tag).
// When the audiomix tag is absent, initAudioMixer leaves audioMixer nil.
type audioMixerIntf interface {
	AddSource(peerID string, remote *webrtc.TrackRemote)
	RemoveSource(peerID string)
	AddSubscriber(peerID string, pc *webrtc.PeerConnection) (*webrtc.TrackLocalStaticRTP, error)
	RemoveSubscriber(peerID string)
	Close()
}

// svcTargetSetter is implemented by any SVC filter that supports layer targeting.
type svcTargetSetter interface {
	SetTargetLayers(maxSpatial, maxTemporal uint8) error
}

// Room represents a single conference room.
// It manages Peers and Routers and owns the shared webrtc.API instance.
type Room struct {
	ID               string
	mu               sync.RWMutex
	peers            map[string]*Peer
	routers          map[string]*Router          // trackID -> Router
	simulcastRouters map[string]*SimulcastRouter // streamID -> SimulcastRouter
	rtcpHandlers     map[string]*rtcphandler.Handler // publisherPeerID -> Handler
	remoteRouters    map[string]RemoteRouter     // trackID -> RemoteRouter
	cascadeNotifier  CascadeNotifier
	ctx              context.Context
	cancel           context.CancelFunc
	api              *webrtc.API
	cfg              *config.ServerConfig
	bweRegistry      *bwe.BWERegistry
	dcRelay          *datachannel.Relay
	audioMixer       audioMixerIntf
	recording        recording.RecordingSession
}

// videoRTCPFeedback is the standard set of RTCP feedback messages for video codecs.
var videoRTCPFeedback = []webrtc.RTCPFeedback{
	{Type: "goog-remb"},
	{Type: "ccm", Parameter: "fir"},
	{Type: "nack"},
	{Type: "nack", Parameter: "pli"},
}

// newMediaEngine creates a MediaEngine with codecs registered according to cfg.
func newMediaEngine(cfg config.CodecConfig) (*webrtc.MediaEngine, error) {
	m := &webrtc.MediaEngine{}

	// Audio codecs
	for _, codec := range cfg.EnabledAudio {
		switch codec {
		case "opus":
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
		}
	}

	// Video codecs
	for _, codec := range cfg.EnabledVideo {
		switch codec {
		case "h264":
			if err := m.RegisterCodec(webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:     "video/H264",
					ClockRate:    90000,
					SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
					RTCPFeedback: videoRTCPFeedback,
				},
				PayloadType: 106,
			}, webrtc.RTPCodecTypeVideo); err != nil {
				return nil, err
			}
		case "vp9":
			if err := m.RegisterCodec(webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:     "video/VP9",
					ClockRate:    90000,
					SDPFmtpLine:  "profile-id=0",
					RTCPFeedback: videoRTCPFeedback,
				},
				PayloadType: 98,
			}, webrtc.RTPCodecTypeVideo); err != nil {
				return nil, err
			}
		case "av1":
			if err := m.RegisterCodec(webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:     "video/AV1",
					ClockRate:    90000,
					SDPFmtpLine:  "",
					RTCPFeedback: videoRTCPFeedback,
				},
				PayloadType: 35,
			}, webrtc.RTPCodecTypeVideo); err != nil {
				return nil, err
			}
		}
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

// newSubscriberAPI creates a per-subscriber webrtc.API with GCC-based BWE interceptor.
// The GCC estimator is registered in bweRegistry under peerID once the PC is created.
func (r *Room) newSubscriberAPI(peerID string) (*webrtc.API, error) {
	m, err := newMediaEngine(r.cfg.Codecs)
	if err != nil {
		return nil, err
	}
	i := &interceptor.Registry{}

	gccFactory, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(
			gcc.SendSideBWEInitialBitrate(r.cfg.BWE.InitialBitrate),
			gcc.SendSideBWEMinBitrate(r.cfg.BWE.MinBitrate),
			gcc.SendSideBWEMaxBitrate(r.cfg.BWE.MaxBitrate),
		)
	})
	if err != nil {
		return nil, fmt.Errorf("newSubscriberAPI: create GCC interceptor: %w", err)
	}

	gccFactory.OnNewPeerConnection(func(id string, estimator cc.BandwidthEstimator) {
		r.bweRegistry.Register(peerID, estimator)
	})

	i.Add(gccFactory)

	if err := webrtc.RegisterDefaultInterceptors(m, i); err != nil {
		return nil, fmt.Errorf("newSubscriberAPI: register default interceptors: %w", err)
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(i),
	), nil
}

// NewRoom creates a Room with its own cancellable context derived from parentCtx.
func NewRoom(id string, cfg *config.ServerConfig, parentCtx context.Context) (*Room, error) {
	m, err := newMediaEngine(cfg.Codecs)
	if err != nil {
		return nil, err
	}
	api, err := newAPI(m)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parentCtx)
	r := &Room{
		ID:               id,
		peers:            make(map[string]*Peer),
		routers:          make(map[string]*Router),
		simulcastRouters: make(map[string]*SimulcastRouter),
		rtcpHandlers:     make(map[string]*rtcphandler.Handler),
		remoteRouters:    make(map[string]RemoteRouter),
		ctx:              ctx,
		cancel:           cancel,
		api:              api,
		cfg:              cfg,
	}
	if cfg.BWE.Enabled {
		r.bweRegistry = bwe.NewBWERegistry()
		r.setupBWEListener()
	}
	r.dcRelay = datachannel.NewRelay()
	r.initAudioMixer()
	return r, nil
}

// PeerCount returns the current number of peers in the room.
func (r *Room) PeerCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.peers)
}

// nackRateLimit returns the configured NACK rate limit.
func (r *Room) nackRateLimit() int {
	return r.cfg.RTCP.NACKRateLimit
}

// iceServers converts the config ICEServers to webrtc.ICEServer slice.
func (r *Room) iceServers() []webrtc.ICEServer {
	servers := make([]webrtc.ICEServer, 0, len(r.cfg.ICEServers))
	for _, s := range r.cfg.ICEServers {
		ice := webrtc.ICEServer{URLs: s.URLs}
		if s.Username != "" {
			ice.Username = s.Username
		}
		if s.Credential != "" {
			ice.Credential = s.Credential
		}
		servers = append(servers, ice)
	}
	return servers
}

// CreatePublisherPC creates a PeerConnection for the publisher role (recvonly audio + video).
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
	if len(r.cfg.Codecs.EnabledVideo) > 0 {
		if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
			Direction: webrtc.RTPTransceiverDirectionRecvonly,
		}); err != nil {
			_ = pc.Close()
			return nil, err
		}
	}
	slog.Info("publisher PC created", "peerID", peerID)
	return pc, nil
}

// CreateSubscriberPC creates a PeerConnection for the subscriber role.
// When BWE.GCCEnabled is true, a per-subscriber API with GCC interceptor is used.
func (r *Room) CreateSubscriberPC(peerID string) (*webrtc.PeerConnection, error) {
	api := r.api
	if r.cfg.BWE.Enabled && r.cfg.BWE.GCCEnabled {
		subAPI, err := r.newSubscriberAPI(peerID)
		if err != nil {
			return nil, fmt.Errorf("CreateSubscriberPC: %w", err)
		}
		api = subAPI
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{
		ICEServers: r.iceServers(),
	})
	if err != nil {
		return nil, err
	}
	slog.Info("subscriber PC created", "peerID", peerID)
	return pc, nil
}

// AddPeer adds a Peer to the room. Returns an error if the peerID already exists
// or if the room has reached its maximum peer limit.
// After adding the peer, notifies all pre-existing peers that a new peer has joined.
// When the audio mixer is active, registers the peer as a subscriber so that the
// mixer track is added to the peer's SubscriberPC before SubscribeExistingTracks
// triggers SDP renegotiation.
func (r *Room) AddPeer(peer *Peer) error {
	r.mu.Lock()
	if _, exists := r.peers[peer.ID]; exists {
		r.mu.Unlock()
		return fmt.Errorf("peer %q already exists in room %q", peer.ID, r.ID)
	}
	if max := r.cfg.Room.MaxPeers; max > 0 && len(r.peers) >= max {
		r.mu.Unlock()
		return fmt.Errorf("room %q is full: max peers (%d) reached", r.ID, max)
	}
	r.peers[peer.ID] = peer
	slog.Info("peer added", "roomID", r.ID, "peerID", peer.ID)

	// Notify pre-existing peers that a new peer has joined.
	payload, _ := json.Marshal(signaling.PeerEventPayload{PeerID: peer.ID})
	msg := signaling.SignalingMessage{
		Type:    signaling.TypePeerJoined,
		Payload: payload,
	}
	for id, p := range r.peers {
		if id == peer.ID {
			continue
		}
		if p.SendMessage == nil {
			continue
		}
		if err := p.SendMessage(msg); err != nil {
			slog.Error("AddPeer: failed to send peer_joined", "peerID", id, "error", err)
		}
	}
	r.mu.Unlock()

	// Register the new peer as a mixer subscriber outside the lock to avoid
	// holding the room mutex while calling pc.AddTrack (which may acquire
	// PeerConnection-internal locks).
	if r.audioMixer != nil && peer.SubscriberPC != nil {
		if _, err := r.audioMixer.AddSubscriber(peer.ID, peer.SubscriberPC); err != nil {
			slog.Error("AddPeer: audioMixer.AddSubscriber failed", "peerID", peer.ID, "error", err)
		}
	}

	return nil
}

// setupBWEListener registers a callback on bweRegistry that updates each
// SimulcastRouter's layerSelector when the estimated bitrate changes.
func (r *Room) setupBWEListener() {
	r.bweRegistry.OnBitrateChange(func(_ string, _ int) {
		r.applyBWE(r.bweRegistry.MinBitrate())
	})
}

// InjectEstimatedBitrate simulates a BWE update for testing.
func (r *Room) InjectEstimatedBitrate(bps int) {
	r.applyBWE(bps)
}

// applyBWE updates all SimulcastRouters' layer selection based on the given bitrate.
func (r *Room) applyBWE(bps int) {
	r.mu.RLock()
	routers := make([]*SimulcastRouter, 0, len(r.simulcastRouters))
	for _, sr := range r.simulcastRouters {
		routers = append(routers, sr)
	}
	r.mu.RUnlock()

	for _, sr := range routers {
		ls := sr.LayerSelector()
		if ls == nil {
			continue
		}
		bp := sr.BitrateProbe()
		if bp != nil {
			for _, l := range []track.Layer{track.LayerLow, track.LayerMid, track.LayerHigh} {
				ls.UpdateLayerBitrate(l, bp.Bitrate(l))
			}
		}
		newLayer, changed := ls.UpdateBitrate(bps)
		if changed {
			if err := sr.SwitchLayer(newLayer); err != nil {
				slog.Warn("applyBWE: SwitchLayer failed", "error", err)
			}
		}
	}
}

// SetLayerMode sets the layer selection mode for the SimulcastRouter identified
// by streamID. ModeAuto enables BWE-driven layer selection; ModeManual disables it.
func (r *Room) SetLayerMode(streamID string, mode bwe.Mode) error {
	r.mu.RLock()
	sr, ok := r.simulcastRouters[streamID]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("simulcast router not found for stream %q", streamID)
	}
	ls := sr.LayerSelector()
	if ls == nil {
		return nil
	}
	ls.SetMode(mode)
	return nil
}

// RemovePeer closes the Peer, removes its Router senders, and removes it from
// the room. If it was the last Peer, the Room context is cancelled.
// Remaining peers are notified of the departure via peer_left message.
func (r *Room) RemovePeer(peerID string) {
	r.mu.Lock()

	peer, ok := r.peers[peerID]
	if !ok {
		r.mu.Unlock()
		return
	}
	peer.Close()
	delete(r.peers, peerID)
	r.dcRelay.RemovePeer(peerID)
	slog.Info("peer removed", "roomID", r.ID, "peerID", peerID)

	if r.bweRegistry != nil {
		r.bweRegistry.Unregister(peerID)
	}

	// Notify remaining peers that this peer has left.
	payload, _ := json.Marshal(signaling.PeerEventPayload{PeerID: peerID})
	msg := signaling.SignalingMessage{
		Type:    signaling.TypePeerLeft,
		Payload: payload,
	}
	for id, p := range r.peers {
		if p.SendMessage == nil {
			continue
		}
		if err := p.SendMessage(msg); err != nil {
			slog.Error("RemovePeer: failed to send peer_left", "peerID", id, "error", err)
		}
	}

	// Snapshot the cascade notifier under the lock so we can call it after
	// releasing the lock (avoid calling external code while holding r.mu).
	cn := r.cascadeNotifier

	// Remove this peer's sender from all routers and close any routers
	// owned by the departing peer (publisher departure).
	var removedTrackIDs []string
	for trackID, router := range r.routers {
		router.RemoveSender(peerID)
		slog.Debug("sender removed from router", "trackID", trackID, "peerID", peerID)
		if router.PublisherID == peerID {
			router.Close()
			delete(r.routers, trackID)
			slog.Debug("router closed and removed", "trackID", trackID, "peerID", peerID)
			if cn != nil {
				removedTrackIDs = append(removedTrackIDs, trackID)
			}
		}
	}

	// Remove this peer's sender from all simulcast routers and close any
	// simulcast routers owned by the departing peer (publisher departure).
	var removedStreamIDs []string
	for streamID, sr := range r.simulcastRouters {
		sr.RemoveSender(peerID)
		slog.Debug("sender removed from simulcast router", "streamID", streamID, "peerID", peerID)
		if sr.PublisherID == peerID {
			sr.Close()
			delete(r.simulcastRouters, streamID)
			slog.Debug("simulcast router closed and removed", "streamID", streamID, "peerID", peerID)
			if cn != nil {
				removedStreamIDs = append(removedStreamIDs, streamID)
			}
		}
	}

	// Remove this peer's sender from all remote (cascade) relay routers.
	for key, rr := range r.remoteRouters {
		rr.RemoveSender(peerID)
		slog.Debug("sender removed from remote router", "key", key, "peerID", peerID)
	}

	isLastPeer := len(r.peers) == 0
	if isLastPeer {
		slog.Info("last peer left, cancelling room context", "roomID", r.ID)
		r.cancel()
	}
	r.mu.Unlock()

	// Notify remote cascade nodes about removed tracks (outside the lock to
	// avoid holding r.mu while calling external code).
	if cn != nil {
		for _, trackID := range removedTrackIDs {
			cn.BroadcastTrackRemoved(r.ID, trackID)
		}
		for _, streamID := range removedStreamIDs {
			cn.BroadcastTrackRemoved(r.ID, streamID)
		}
	}

	// If this was the last peer and the room is recording, stop the recording
	// to finalize files before the room context is cancelled.
	if isLastPeer {
		if err := r.StopRecording(); err != nil {
			slog.Error("RemovePeer: failed to stop recording on last peer departure", "roomID", r.ID, "error", err)
		}
	}

	// Clean up audio mixer source and subscriber for the departing peer outside
	// the room lock to avoid holding the room mutex while calling Mixer internals
	// (mirrors the same pattern used in AddPeer for AddSubscriber).
	if r.audioMixer != nil {
		r.audioMixer.RemoveSource(peerID)
		r.audioMixer.RemoveSubscriber(peerID)
	}
}

// ForwardPLIToPublisher sends a PLI to the publisher of the local Router
// identified by trackID. It is called by CascadeManager when a remote
// subscriber requests a keyframe via RTCP feedback.
func (r *Room) ForwardPLIToPublisher(trackID string) {
	r.mu.RLock()
	router, ok := r.routers[trackID]
	r.mu.RUnlock()
	if !ok {
		return
	}
	pubID := router.PublisherID
	r.mu.RLock()
	pubPeer := r.peers[pubID]
	r.mu.RUnlock()
	if pubPeer == nil {
		return
	}
	h := r.rtcpHandlerForPeer(pubID, pubPeer.PublisherPC)
	h.ForwardPLI(router.LastSSRC())
}

// SetCascadeNotifier sets the CascadeNotifier on this room. It should be called
// before any peers join. Safe to call with nil to disable cascade notification.
func (r *Room) SetCascadeNotifier(n CascadeNotifier) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cascadeNotifier = n
}

// AddRemoteRouter registers a RemoteRouter under the given key (trackID).
// It is called by the CascadeManager when a remote track is announced.
// The method also adds the remote track to all current subscribers and sends
// an SDP renegotiation offer to each of them.
func (r *Room) AddRemoteRouter(key string, rr RemoteRouter) {
	r.mu.Lock()
	r.remoteRouters[key] = rr
	tl := rr.TrackLocal()
	// Collect current peers under the write lock.
	currentPeers := make([]*Peer, 0, len(r.peers))
	for _, p := range r.peers {
		currentPeers = append(currentPeers, p)
	}
	r.mu.Unlock()

	if tl == nil {
		return
	}

	for _, p := range currentPeers {
		if p.SubscriberPC == nil {
			continue
		}
		if _, err := p.SubscriberPC.AddTrack(tl); err != nil {
			slog.Error("AddRemoteRouter: failed to add track to subscriber PC",
				"peerID", p.ID, "key", key, "error", err)
			continue
		}
		rr.AddSender(p.ID, tl)

		offer, err := p.SubscriberPC.CreateOffer(nil)
		if err != nil {
			slog.Error("AddRemoteRouter: failed to create offer", "peerID", p.ID, "error", err)
			continue
		}
		if err := p.SubscriberPC.SetLocalDescription(offer); err != nil {
			slog.Error("AddRemoteRouter: failed to set local description", "peerID", p.ID, "error", err)
			continue
		}
		if p.SendMessage != nil {
			payload, _ := json.Marshal(signaling.SDPPayload{
				SDP:    offer.SDP,
				Type:   "offer",
				Target: "subscriber",
			})
			msg := signaling.SignalingMessage{
				Type:    signaling.TypeOffer,
				Payload: payload,
			}
			if err := p.SendMessage(msg); err != nil {
				slog.Error("AddRemoteRouter: failed to send subscriber offer", "peerID", p.ID, "error", err)
			}
		}
	}
	slog.Info("remote router added", "roomID", r.ID, "key", key)
}

// GetRemoteRouter calls fn with the RemoteRouter registered under key, or nil if
// no such router exists. fn is called without holding the room lock.
func (r *Room) GetRemoteRouter(key string, fn func(RemoteRouter)) {
	r.mu.RLock()
	rr := r.remoteRouters[key]
	r.mu.RUnlock()
	fn(rr)
}

// RemoteRouterKeys returns a snapshot of the current remote router keys.
func (r *Room) RemoteRouterKeys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := make([]string, 0, len(r.remoteRouters))
	for k := range r.remoteRouters {
		keys = append(keys, k)
	}
	return keys
}

// RemoveRemoteRouter removes the RemoteRouter registered under key and closes it.
func (r *Room) RemoveRemoteRouter(key string) {
	r.mu.Lock()
	rr, ok := r.remoteRouters[key]
	if ok {
		delete(r.remoteRouters, key)
	}
	r.mu.Unlock()
	if ok {
		rr.Close()
		slog.Info("remote router removed", "roomID", r.ID, "key", key)
	}
}

// SwitchLayer switches the simulcast forwarding layer for the given trackID.
func (r *Room) SwitchLayer(trackID string, layer track.Layer) error {
	r.mu.RLock()
	sr, ok := r.simulcastRouters[trackID]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("simulcast router not found for track %q", trackID)
	}
	return sr.SwitchLayer(layer)
}

// SetSVCTarget changes the SVC layer target for the given track.
// It returns an error if the track is not found or does not have an SVCFilter set.
func (r *Room) SetSVCTarget(trackID string, maxSpatial, maxTemporal uint8) error {
	r.mu.RLock()
	router, ok := r.routers[trackID]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("router not found for track %q", trackID)
	}
	router.mu.RLock()
	f := router.filter
	router.mu.RUnlock()
	setter, ok := f.(svcTargetSetter)
	if !ok {
		return fmt.Errorf("track %q does not have an SVCFilter", trackID)
	}
	return setter.SetTargetLayers(maxSpatial, maxTemporal)
}

// SubscribeExistingTracks adds all currently active tracks (from other peers)
// to the given peer's SubscriberPC and sends a single renegotiation offer.
// Routers whose trackLocal is nil (OnTrack not yet fired) are skipped.
// SimulcastRouters are also included.
func (r *Room) SubscribeExistingTracks(peer *Peer) error {
	r.mu.RLock()
	type routerEntry struct {
		router     *Router
		trackLocal *webrtc.TrackLocalStaticRTP
	}
	type simulcastEntry struct {
		sr         *SimulcastRouter
		trackLocal *webrtc.TrackLocalStaticRTP
	}
	entries := make([]routerEntry, 0, len(r.routers))
	for _, router := range r.routers {
		if router.PublisherID == peer.ID {
			continue
		}
		tl := router.TrackLocal()
		if tl == nil {
			continue
		}
		entries = append(entries, routerEntry{router: router, trackLocal: tl})
	}
	srEntries := make([]simulcastEntry, 0, len(r.simulcastRouters))
	for _, sr := range r.simulcastRouters {
		if sr.PublisherID == peer.ID {
			continue
		}
		tl := sr.TrackLocal()
		if tl == nil {
			continue
		}
		srEntries = append(srEntries, simulcastEntry{sr: sr, trackLocal: tl})
	}
	r.mu.RUnlock()

	if len(entries) == 0 && len(srEntries) == 0 && len(r.dcRelay.ActiveLabels()) == 0 {
		return nil
	}

	for _, e := range entries {
		sender, err := peer.SubscriberPC.AddTrack(e.trackLocal)
		if err != nil {
			slog.Error("SubscribeExistingTracks: failed to add track", "peerID", peer.ID, "error", err)
			continue
		}
		e.router.AddSender(peer.ID, e.trackLocal)
		pubID := e.router.PublisherID
		r.mu.RLock()
		pubPeer := r.peers[pubID]
		r.mu.RUnlock()
		if pubPeer != nil {
			rtcpHandler := r.rtcpHandlerForPeer(pubID, pubPeer.PublisherPC)
			go readSubscriberRTCP(sender, e.router, rtcpHandler, peer.ID)
		}
	}

	for _, e := range srEntries {
		sender, err := peer.SubscriberPC.AddTrack(e.trackLocal)
		if err != nil {
			slog.Error("SubscribeExistingTracks: failed to add simulcast track", "peerID", peer.ID, "error", err)
			continue
		}
		e.sr.AddSender(peer.ID, e.trackLocal)
		pubID := e.sr.PublisherID
		r.mu.RLock()
		pubPeer := r.peers[pubID]
		r.mu.RUnlock()
		if pubPeer != nil {
			rtcpHandler := r.rtcpHandlerForPeer(pubID, pubPeer.PublisherPC)
			go readSubscriberRTCP(sender, e.sr, rtcpHandler, peer.ID)
		}
	}

	// Subscribe to existing DataChannel labels.
	for _, label := range r.dcRelay.ActiveLabels() {
		subDC, err := peer.SubscriberPC.CreateDataChannel(label, nil)
		if err != nil {
			slog.Error("SubscribeExistingTracks: failed to create data channel",
				"peerID", peer.ID, "label", label, "error", err)
			continue
		}
		r.dcRelay.RegisterSubscriberChannel(peer.ID, label, subDC)
	}

	offer, err := peer.SubscriberPC.CreateOffer(nil)
	if err != nil {
		return fmt.Errorf("SubscribeExistingTracks: create offer: %w", err)
	}
	if err := peer.SubscriberPC.SetLocalDescription(offer); err != nil {
		return fmt.Errorf("SubscribeExistingTracks: set local description: %w", err)
	}

	if peer.SendMessage != nil {
		payload, _ := json.Marshal(signaling.SDPPayload{
			SDP:    offer.SDP,
			Type:   "offer",
			Target: "subscriber",
		})
		msg := signaling.SignalingMessage{
			Type:    signaling.TypeOffer,
			Payload: payload,
		}
		if err := peer.SendMessage(msg); err != nil {
			return fmt.Errorf("SubscribeExistingTracks: send offer: %w", err)
		}
	}

	slog.Info("SubscribeExistingTracks: sent offer", "peerID", peer.ID, "trackCount", len(entries)+len(srEntries))
	return nil
}

// readSubscriberRTCP reads RTCP packets from a subscriber's RTPSender and
// dispatches NACK, PLI, and FIR to the appropriate handlers.
func readSubscriberRTCP(sender *webrtc.RTPSender, router nackRouter, handler *rtcphandler.Handler, peerID string) {
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, pkt := range packets {
			switch p := pkt.(type) {
			case *rtcp.TransportLayerNack:
				router.HandleNACK(peerID, p)
			case *rtcp.PictureLossIndication:
				handler.ForwardPLI(p.MediaSSRC)
			case *rtcp.FullIntraRequest:
				handler.ForwardFIR(p)
			}
		}
	}
}

// rtcpHandlerForPeer returns (or creates) the RTCP Handler for the given
// publisher peer, using the publisher's PeerConnection.
func (r *Room) rtcpHandlerForPeer(peerID string, pubPC *webrtc.PeerConnection) *rtcphandler.Handler {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, ok := r.rtcpHandlers[peerID]; ok {
		return h
	}
	h := rtcphandler.NewHandler(r.cfg.RTCP.PLIThrottleInterval, pubPC)
	r.rtcpHandlers[peerID] = h
	return h
}

// SetupOnTrack registers the OnTrack callback on the Peer's Publisher PC.
// When a track arrives it creates a Router (non-simulcast) or SimulcastRouter
// (simulcast, detected by non-empty RID), adds senders to all other Peers,
// sends Subscriber PC offers, and starts the packet forwarding loop.
func (r *Room) SetupOnTrack(peer *Peer) {
	peer.PublisherPC.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		rid := remote.RID()
		trackID := remote.ID()
		slog.Info("OnTrack received", "roomID", r.ID, "peerID", peer.ID, "trackID", trackID, "rid", rid)

		if rid == "" {
			// RID が空の場合でも streamID が既存の simulcastRouters に存在する場合は
			// SimulcastRouter にレイヤーとして追加する（ブラウザによる RID 遅延対応）。
			// SSRC をキーとして使い、空文字列 RID は LayerTable に登録しない。
			streamID := remote.StreamID()
			r.mu.RLock()
			sr, existsInSimulcast := r.simulcastRouters[streamID]
			r.mu.RUnlock()
			if existsInSimulcast {
				slog.Info("OnTrack: rid is empty but streamID exists in simulcastRouters, adding via SSRC",
					"roomID", r.ID, "peerID", peer.ID, "trackID", trackID, "streamID", streamID,
					"ssrc", remote.SSRC())
				go sr.ForwardPackets(remote)
				return
			}

			// If the audio mixer is active, route Opus tracks through it instead
			// of creating a per-track Router.
			if remote.Codec().RTPCodecCapability.MimeType == webrtc.MimeTypeOpus && r.audioMixer != nil {
				r.audioMixer.AddSource(peer.ID, remote)
				return
			}

			// Non-simulcast: use the existing Router logic.
			trackLocal, err := webrtc.NewTrackLocalStaticRTP(
				remote.Codec().RTPCodecCapability,
				trackID,
				streamID,
			)
			if err != nil {
				slog.Error("failed to create local track", "error", err)
				return
			}

			router := NewRouter(r.ctx, peer.ID, r.cfg.Buffer.Size, r.nackRateLimit())
			router.SetTrackLocal(trackLocal)
			r.mu.RLock()
			recSession := r.recording
			r.mu.RUnlock()
			if recSession != nil {
				if sink, err := recSession.AddTrack(trackID, remote.Codec().RTPCodecCapability.MimeType); err != nil {
					slog.Error("SetupOnTrack: failed to add track to recording session", "trackID", trackID, "error", err)
				} else if sink != nil {
					router.SetRecordingSink(sink)
				}
			}
			r.mu.Lock()
			r.routers[trackID] = router
			r.mu.Unlock()
			slog.Info("router created", "roomID", r.ID, "trackID", trackID)

			rtcpHandler := r.rtcpHandlerForPeer(peer.ID, peer.PublisherPC)

			switch remote.Codec().RTPCodecCapability.MimeType {
			case webrtc.MimeTypeVP9:
				svcFilter, err := vp9.NewSVCFilter(2, 2)
				if err != nil {
					slog.Error("failed to create SVCFilter", "error", err)
				} else {
					router.SetFilter(svcFilter, func(ssrc uint32) {
						rtcpHandler.ForwardPLI(ssrc)
					})
				}
			case webrtc.MimeTypeAV1:
				svcFilter, err := av1.NewSVCFilter(2, 2)
				if err != nil {
					slog.Error("failed to create AV1 SVCFilter", "error", err)
				} else {
					router.SetFilter(svcFilter, func(ssrc uint32) {
						rtcpHandler.ForwardPLI(ssrc)
					})
				}
			}

			r.mu.RLock()
			otherPeers := make([]*Peer, 0, len(r.peers))
			for id, p := range r.peers {
				if id != peer.ID {
					otherPeers = append(otherPeers, p)
				}
			}
			r.mu.RUnlock()

			for _, other := range otherPeers {
				sender, err := other.SubscriberPC.AddTrack(trackLocal)
				if err != nil {
					slog.Error("failed to add track to subscriber PC",
						"peerID", other.ID,
						"error", err,
						"codec", remote.Codec().RTPCodecCapability.MimeType,
						"payloadType", remote.PayloadType())
					continue
				}
				router.AddSender(other.ID, trackLocal)
				go readSubscriberRTCP(sender, router, rtcpHandler, other.ID)

				offer, err := other.SubscriberPC.CreateOffer(nil)
				if err != nil {
					slog.Error("failed to create subscriber offer", "peerID", other.ID, "error", err)
					continue
				}
				if err := other.SubscriberPC.SetLocalDescription(offer); err != nil {
					slog.Error("failed to set local description", "peerID", other.ID, "error", err)
					continue
				}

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

			// Notify cascade peers about the new local track.
			r.mu.RLock()
			cn := r.cascadeNotifier
			r.mu.RUnlock()
			if cn != nil {
				cn.BroadcastTrackAdded(r.ID, TrackMeta{
					TrackID:  trackID,
					StreamID: streamID,
					Codec:    remote.Codec().RTPCodecCapability.MimeType,
					PeerID:   peer.ID,
				})
				router.SetCascadeRelay(func(pkt *rtp.Packet) {
					cn.RelayRTP(r.ID, trackID, remote.Codec().RTPCodecCapability.MimeType, pkt)
				})
			}

			go router.ForwardPackets(remote)
			return
		}

		// Simulcast: group by StreamID.
		streamID := remote.StreamID()

		r.mu.Lock()
		sr, exists := r.simulcastRouters[streamID]
		if !exists {
			// First RID for this stream: create SimulcastRouter and distribute to subscribers.
			sr = NewSimulcastRouter(r.ctx, peer.ID, peer.PublisherPC, r.cfg.Buffer.Size, r.nackRateLimit(), r.cfg.BWE.Enabled, r.cfg.BWE)
			trackLocal, err := webrtc.NewTrackLocalStaticRTP(
				remote.Codec().RTPCodecCapability,
				remote.ID(),
				streamID,
			)
			if err != nil {
				r.mu.Unlock()
				slog.Error("failed to create simulcast track local", "error", err)
				return
			}
			sr.SetTrackLocal(trackLocal)
			r.mu.RLock()
			recSession := r.recording
			r.mu.RUnlock()
			if recSession != nil {
				if sink, err := recSession.AddTrack(remote.ID(), remote.Codec().RTPCodecCapability.MimeType); err != nil {
					slog.Error("SetupOnTrack: failed to add simulcast track to recording session", "trackID", remote.ID(), "error", err)
				} else if sink != nil {
					sr.SetRecordingSink(sink)
				}
			}
			r.simulcastRouters[streamID] = sr
			r.mu.Unlock()

			rtcpHandler := r.rtcpHandlerForPeer(peer.ID, peer.PublisherPC)

			r.mu.RLock()
			otherPeers := make([]*Peer, 0, len(r.peers))
			for id, p := range r.peers {
				if id != peer.ID {
					otherPeers = append(otherPeers, p)
				}
			}
			r.mu.RUnlock()

			for _, other := range otherPeers {
				sender, err := other.SubscriberPC.AddTrack(trackLocal)
				if err != nil {
					slog.Error("failed to add simulcast track",
						"peerID", other.ID,
						"error", err,
						"codec", remote.Codec().RTPCodecCapability.MimeType,
						"payloadType", remote.PayloadType())
					continue
				}
				sr.AddSender(other.ID, trackLocal)
				go readSubscriberRTCP(sender, sr, rtcpHandler, other.ID)

				offer, err := other.SubscriberPC.CreateOffer(nil)
				if err != nil {
					slog.Error("failed to create subscriber offer", "peerID", other.ID, "error", err)
					continue
				}
				if err := other.SubscriberPC.SetLocalDescription(offer); err != nil {
					slog.Error("failed to set local description", "peerID", other.ID, "error", err)
					continue
				}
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
		} else {
			r.mu.Unlock()
		}

		if err := sr.AddLayer(rid, remote); err != nil {
			slog.Warn("AddLayer failed", "rid", rid, "error", err)
		}

		go sr.ForwardPackets(remote)
	})
}

// SetupOnDataChannel registers the OnDataChannel callback on the Peer's Publisher PC.
// When a DataChannel arrives from the publisher, it is broadcast to all other peers'
// Subscriber PCs via the dcRelay.
func (r *Room) SetupOnDataChannel(peer *Peer) {
	peer.PublisherPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		label := dc.Label()
		if !r.dcRelay.Filter(label) {
			return
		}
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			r.dcRelay.Broadcast(peer.ID, label, msg)
		})

		r.dcRelay.AddActiveLabel(label)

		// Take a snapshot of current peers under RLock to avoid holding the
		// lock while calling CreateDataChannel (which may block).
		r.mu.RLock()
		type peerEntry struct {
			id string
			p  *Peer
		}
		otherPeers := make([]peerEntry, 0, len(r.peers))
		for id, p := range r.peers {
			if id != peer.ID {
				otherPeers = append(otherPeers, peerEntry{id: id, p: p})
			}
		}
		r.mu.RUnlock()

		for _, entry := range otherPeers {
			subDC, err := entry.p.SubscriberPC.CreateDataChannel(label, nil)
			if err != nil {
				slog.Error("SetupOnDataChannel: failed to create data channel",
					"peerID", entry.id, "label", label, "error", err)
				continue
			}
			r.dcRelay.RegisterSubscriberChannel(entry.id, label, subDC)

			// Wait for the subscriber PC to reach stable state before sending
			// a new offer, since OnTrack may have already triggered an offer
			// that has not yet been answered.
			go r.sendSubscriberOfferWhenStable(entry.p, entry.id)
		}
	})
}

// sendSubscriberOfferWhenStable waits until the subscriber PC reaches stable
// signaling state, then creates and sends a renegotiation offer. This avoids
// the race where OnDataChannel and OnTrack both try to call SetLocalDescription
// concurrently on the same subscriber PC.
func (r *Room) sendSubscriberOfferWhenStable(p *Peer, peerID string) {
	// Serialize per-peer renegotiation: if two DCs are created in rapid
	// succession, only one offer (containing both) will be sent.
	p.renego.Lock()
	defer p.renego.Unlock()

	// Wait for stable signaling state using a callback instead of polling.
	if p.SubscriberPC.SignalingState() != webrtc.SignalingStateStable {
		stableCh := make(chan struct{}, 1)
		p.SubscriberPC.OnSignalingStateChange(func(state webrtc.SignalingState) {
			if state == webrtc.SignalingStateStable {
				select {
				case stableCh <- struct{}{}:
				default:
				}
			}
		})
		// Re-check after registering callback to avoid race.
		if p.SubscriberPC.SignalingState() == webrtc.SignalingStateStable {
			// Already stable, proceed.
		} else {
			const maxWait = 5 * time.Second
			timer := time.NewTimer(maxWait)
			defer timer.Stop()
			select {
			case <-p.Context().Done():
				return
			case <-timer.C:
				slog.Warn("sendSubscriberOfferWhenStable: timed out waiting for stable state", "peerID", peerID)
				return
			case <-stableCh:
			}
		}
	}

	// Check whether the local description already includes a DataChannel section.
	// If it does, the DC was negotiated in a previous offer and no renegotiation
	// is needed. This handles the case where OnDataChannel fires before OnTrack
	// and the DC was included in the initial track offer.
	if ld := p.SubscriberPC.LocalDescription(); ld != nil {
		sess, err := ld.Unmarshal()
		if err == nil {
			alreadyNegotiated := false
			for _, m := range sess.MediaDescriptions {
				if m.MediaName.Media == "application" {
					alreadyNegotiated = true
					break
				}
			}
			if alreadyNegotiated {
				slog.Debug("sendSubscriberOfferWhenStable: DC already negotiated, skipping renegotiation", "peerID", peerID)
				return
			}
		}
	}
	offer, err := p.SubscriberPC.CreateOffer(nil)
	if err != nil {
		slog.Error("sendSubscriberOfferWhenStable: failed to create offer", "peerID", peerID, "error", err)
		return
	}
	if err := p.SubscriberPC.SetLocalDescription(offer); err != nil {
		slog.Error("sendSubscriberOfferWhenStable: failed to set local description", "peerID", peerID, "error", err)
		return
	}
	if p.SendMessage != nil {
		payload, _ := json.Marshal(signaling.SDPPayload{
			SDP:    offer.SDP,
			Type:   "offer",
			Target: "subscriber",
		})
		msg := signaling.SignalingMessage{
			Type:    signaling.TypeOffer,
			Payload: payload,
		}
		if err := p.SendMessage(msg); err != nil {
			slog.Error("sendSubscriberOfferWhenStable: failed to send offer", "peerID", peerID, "error", err)
			return
		}
		slog.Info("sendSubscriberOfferWhenStable: sent renegotiation offer", "peerID", peerID)
	}
}
