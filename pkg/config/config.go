package config

// ICEServer represents an ICE server configuration.
type ICEServer struct {
	URLs []string
}

// ServerConfig holds configuration for the server.
type ServerConfig struct {
	Addr       string
	ICEServers []ICEServer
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
	}
}
