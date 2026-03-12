package config

import "time"

// ICEServer represents an ICE server configuration.
type ICEServer struct {
	URLs       []string
	Username   string
	Credential string
}

// BufferConfig holds RTP ring buffer configuration.
// Size is the number of slots in the ring buffer (default 512).
// MaxBytes is the memory limit in bytes (default 2MB).
type BufferConfig struct {
	Size     int
	MaxBytes int
}

// RTCPConfig holds RTCP feedback configuration.
// PLIThrottleInterval is the minimum interval between PLI requests (default 1s).
// NACKRateLimit is the maximum number of NACK responses per second (default 100).
type RTCPConfig struct {
	PLIThrottleInterval time.Duration
	NACKRateLimit       int
}

// CodecConfig holds codec configuration for the server.
// EnabledAudio lists the enabled audio codecs (e.g., ["opus"]).
// EnabledVideo lists the enabled video codecs (e.g., ["h264", "vp9", "av1"]).
type CodecConfig struct {
	EnabledAudio []string
	EnabledVideo []string
}

// RoomConfig holds per-room configuration.
// MaxPeers is the maximum number of peers allowed in a room.
// A value of 0 means no limit.
// DisconnectTimeout is how long to wait after a Disconnected state before
// removing the peer. Defaults to 30 seconds.
type RoomConfig struct {
	MaxPeers          int
	DisconnectTimeout time.Duration
}

// AuthConfig holds JWT authentication configuration.
// Enabled controls whether JWT auth is required for joining rooms.
// Secret is the HMAC signing secret used to verify tokens.
type AuthConfig struct {
	Enabled bool
	Secret  string
}

// AudioMixConfig holds server-side audio mixing configuration.
// Enabled controls whether the audio mix feature is active.
// MaxSources is the maximum number of concurrent audio sources.
// BufferDepth is the number of frames held in each source's ring buffer.
// FrameSizeMs is the Opus frame size in milliseconds (e.g. 20).
type AudioMixConfig struct {
	Enabled     bool
	MaxSources  int
	BufferDepth int
	FrameSizeMs int
}

// RecordingConfig holds configuration for server-side recording.
// OutputDir is the directory where recorded files are written (default: "./recordings").
// MaxDuration is the maximum duration of a single recording (default: 2 hours).
// MaxFileSize is the maximum file size in bytes (default: 4 GiB).
// MaxConcurrent is the maximum number of concurrent recordings (default: 5).
type RecordingConfig struct {
	OutputDir     string
	MaxDuration   time.Duration
	MaxFileSize   int64
	MaxConcurrent int
}

// TURNConfig holds TURN server configuration.
// Addr is the address the TURN server listens on (default ":3478").
// Realm is the TURN realm (default "prism").
// AuthSecret is the shared secret used for time-limited TURN credentials.
// PublicIP is the public IP address of the TURN server.
// MinPort is the minimum UDP relay port (default 49152).
// MaxPort is the maximum UDP relay port (default 65535).
// CredentialTTL is the lifetime of TURN credentials (default 24h).
// URL is the TURN URL distributed to clients (e.g. "turn:example.com:3478").
type TURNConfig struct {
	Addr          string
	Realm         string
	AuthSecret    string
	PublicIP      string
	MinPort       uint16
	MaxPort       uint16
	CredentialTTL time.Duration
	URL           string
}

// CascadeConfig holds multi-node relay (cascade) configuration.
// Enabled controls whether this node participates in cascade relay.
// PeerURLs is the list of peer node URLs to connect to.
// ListenAddr is the address on which this node accepts cascade connections.
// SharedSecret is the shared HMAC secret used to authenticate peer nodes.
// HeartbeatInterval is the interval between heartbeat messages (default 5s).
// NodeTimeout is the duration after which an unresponsive peer is considered
// dead (default 15s).
// ReconnectBackoff is the initial back-off duration before reconnecting to a
// lost peer (default 1s).
// MaxReconnectBackoff is the upper bound for the exponential back-off (default 30s).
type CascadeConfig struct {
	Enabled             bool
	PeerURLs            []string
	ListenAddr          string
	SharedSecret        string
	HeartbeatInterval   time.Duration
	NodeTimeout         time.Duration
	ReconnectBackoff    time.Duration
	MaxReconnectBackoff time.Duration
}

// BWEConfig holds Bandwidth Estimation (BWE) configuration.
// Enabled controls whether BWE layer selection (LayerSelector + BitrateProbe)
// is active for SimulcastRouters.
// GCCEnabled controls whether the GCC-based send-side bandwidth estimator is
// used for the subscriber PeerConnection. GCCEnabled requires Enabled = true
// and proper transport-cc header extension negotiation between SFU and client.
// When GCCEnabled = false, bandwidth changes must be injected externally (e.g.
// via Room.InjectEstimatedBitrate).
// InitialBitrate is the starting estimated bitrate in bps (default: 1_000_000).
// MinBitrate is the lower bound in bps (default: 50_000).
// MaxBitrate is the upper bound in bps (default: 50_000_000).
// HysteresisUp is the multiplier required to upgrade a layer (default: 1.2).
// HysteresisDown is the multiplier below which a layer is downgraded (default: 0.8).
// MinHoldDuration is the minimum time between layer switches (default: 2s).
// ProbeWindow is the sliding window used by BitrateProbe (default: 1s).
type BWEConfig struct {
	Enabled         bool
	GCCEnabled      bool          // enables GCC subscriber API (requires Enabled=true)
	InitialBitrate  int           // bps (default: 1_000_000)
	MinBitrate      int           // bps (default: 50_000)
	MaxBitrate      int           // bps (default: 50_000_000)
	HysteresisUp    float64       // default: 1.2
	HysteresisDown  float64       // default: 0.8
	MinHoldDuration time.Duration // default: 2s
	ProbeWindow     time.Duration // default: 1s
}

// ServerConfig holds configuration for the server.
type ServerConfig struct {
	Addr           string
	GRPCAddr       string
	ICEServers     []ICEServer
	Codecs         CodecConfig
	Room           RoomConfig
	Buffer         BufferConfig
	RTCP           RTCPConfig
	Auth           AuthConfig
	BWE            BWEConfig
	AudioMix       AudioMixConfig
	Recording      RecordingConfig
	Cascade        CascadeConfig
	TURN           TURNConfig
	AllowedOrigins []string
}

// DefaultConfig returns a ServerConfig with default values.
func DefaultConfig() ServerConfig {
	return ServerConfig{
		Addr:     ":8080",
		GRPCAddr: "", // gRPC disabled by default; set PRISM_GRPC_ADDR to enable
		ICEServers: []ICEServer{
			{
				URLs: []string{"stun:stun.l.google.com:19302"},
			},
		},
		Codecs: CodecConfig{
			EnabledAudio: []string{"opus"},
			EnabledVideo: []string{"h264"},
		},
		Room: RoomConfig{MaxPeers: 10, DisconnectTimeout: 30 * time.Second},
		Buffer: BufferConfig{
			Size:     512,
			MaxBytes: 2 * 1024 * 1024,
		},
		RTCP: RTCPConfig{
			PLIThrottleInterval: time.Second,
			NACKRateLimit:       100,
		},
		Auth: AuthConfig{Enabled: false},
		BWE: BWEConfig{
			Enabled:         false,
			GCCEnabled:      false,
			InitialBitrate:  1_000_000,
			MinBitrate:      50_000,
			MaxBitrate:      50_000_000,
			HysteresisUp:    1.2,
			HysteresisDown:  0.8,
			MinHoldDuration: 2 * time.Second,
			ProbeWindow:     1 * time.Second,
		},
		AudioMix: AudioMixConfig{
			Enabled:     false,
			MaxSources:  10,
			BufferDepth: 3,
			FrameSizeMs: 20,
		},
		Recording: RecordingConfig{
			OutputDir:     "./recordings",
			MaxDuration:   2 * time.Hour,
			MaxFileSize:   4 * 1024 * 1024 * 1024,
			MaxConcurrent: 5,
		},
		Cascade: CascadeConfig{
			Enabled:             false,
			HeartbeatInterval:   5 * time.Second,
			NodeTimeout:         15 * time.Second,
			ReconnectBackoff:    1 * time.Second,
			MaxReconnectBackoff: 30 * time.Second,
		},
		TURN: TURNConfig{
			Addr:          ":3478",
			Realm:         "prism",
			MinPort:       49152,
			MaxPort:       65535,
			CredentialTTL: 24 * time.Hour,
		},
		AllowedOrigins: []string{"localhost:*", "127.0.0.1:*"},
	}
}
