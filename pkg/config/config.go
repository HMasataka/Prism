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

// ServerConfig holds configuration for the server.
type ServerConfig struct {
	Addr       string
	ICEServers []ICEServer
	Codecs     CodecConfig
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
	}
}
