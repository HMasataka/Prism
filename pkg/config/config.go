package config

// ICEServer represents an ICE server configuration.
type ICEServer struct {
	URLs []string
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
type RoomConfig struct {
	MaxPeers int
}

// ServerConfig holds configuration for the server.
type ServerConfig struct {
	Addr       string
	ICEServers []ICEServer
	Codecs     CodecConfig
	Room       RoomConfig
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
		Room: RoomConfig{MaxPeers: 10},
	}
}
