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
// OfferTimeout is the maximum duration allowed for the offer processing
// pipeline (SetRemoteDescription → CreateAnswer → SetLocalDescription).
// Defaults to 5 seconds.
type RoomConfig struct {
	MaxPeers          int
	DisconnectTimeout time.Duration
	OfferTimeout      time.Duration
}

// AuthConfig holds JWT authentication configuration.
// Enabled controls whether JWT auth is required for joining rooms.
// Secret is the HMAC signing secret used to verify tokens.
type AuthConfig struct {
	Enabled bool
	Secret  string
}

// ServerConfig holds configuration for the server.
type ServerConfig struct {
	Addr           string
	ICEServers     []ICEServer
	Codecs         CodecConfig
	Room           RoomConfig
	Buffer         BufferConfig
	RTCP           RTCPConfig
	Auth           AuthConfig
	AllowedOrigins []string
}

// DefaultConfig returns a ServerConfig with default values.
func DefaultConfig() ServerConfig {
	return ServerConfig{
		Addr: ":8080",
		ICEServers: []ICEServer{
			{
				URLs: []string{"stun:stun.l.google.com:19302"},
			},
		},
		Codecs: CodecConfig{
			EnabledAudio: []string{"opus"},
			EnabledVideo: []string{"h264"},
		},
		Room: RoomConfig{MaxPeers: 10, DisconnectTimeout: 30 * time.Second, OfferTimeout: 5 * time.Second},
		Buffer: BufferConfig{
			Size:     512,
			MaxBytes: 2 * 1024 * 1024,
		},
		RTCP: RTCPConfig{
			PLIThrottleInterval: time.Second,
			NACKRateLimit:       100,
		},
		Auth:           AuthConfig{Enabled: false},
		AllowedOrigins: []string{"localhost:*", "127.0.0.1:*"},
	}
}
