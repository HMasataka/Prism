package turn

import (
	"context"
	"fmt"
	"net"

	"github.com/HMasataka/Prism/pkg/config"
	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// TURNServer wraps a pion/turn server with its underlying UDP connection.
type TURNServer struct {
	server *turn.Server
	// conn is owned by turn.Server; Close is handled by server.Close(). Retained only for Port().
	conn net.PacketConn
}

// NewTURNServer creates a new TURN server from the given configuration.
func NewTURNServer(cfg *config.TURNConfig) (*TURNServer, error) {
	conn, err := net.ListenPacket("udp4", cfg.Addr) //nolint:noctx
	if err != nil {
		return nil, fmt.Errorf("turn: listen on %s: %w", cfg.Addr, err)
	}

	loggerFactory := logging.NewDefaultLoggerFactory()
	logger := loggerFactory.NewLogger("turn")

	relayIP := net.ParseIP(cfg.PublicIP)
	if relayIP == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("turn: invalid public IP %q", cfg.PublicIP)
	}

	server, err := turn.NewServer(turn.ServerConfig{
		Realm:       cfg.Realm,
		AuthHandler: turn.LongTermTURNRESTAuthHandler(cfg.AuthSecret, logger),
		PacketConnConfigs: []turn.PacketConnConfig{
			{
				PacketConn: conn,
				RelayAddressGenerator: &turn.RelayAddressGeneratorPortRange{
					RelayAddress: relayIP,
					Address:      "0.0.0.0",
					MinPort:      cfg.MinPort,
					MaxPort:      cfg.MaxPort,
				},
			},
		},
		LoggerFactory: loggerFactory,
	})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("turn: create server: %w", err)
	}

	return &TURNServer{
		server: server,
		conn:   conn,
	}, nil
}

// Start blocks until ctx is cancelled, then performs a graceful shutdown.
func (s *TURNServer) Start(ctx context.Context) error {
	<-ctx.Done()
	return s.server.Close()
}

// Port returns the local UDP port the server is bound to.
// This is useful in tests when binding to ":0".
func (s *TURNServer) Port() int {
	addr, ok := s.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return 0
	}
	return addr.Port
}

// Close stops the TURN server.
func (s *TURNServer) Close() error {
	return s.server.Close()
}
