package grpc

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	signalingv1 "github.com/HMasataka/Prism/api/proto/signaling/v1"
	"github.com/HMasataka/Prism/internal/auth"
	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/pkg/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
)

// GRPCServer wraps a gRPC server for the SignalingService.
type GRPCServer struct {
	signalingv1.UnimplementedSignalingServiceServer
	cfg         *config.ServerConfig
	roomManager *room.RoomManager
	verifier    auth.Verifier
	server      *grpc.Server
}

// NewGRPCServer creates a GRPCServer. When cfg.Auth.Enabled is true, a JWT
// stream interceptor is registered to validate Bearer tokens on every stream.
func NewGRPCServer(cfg *config.ServerConfig, rm *room.RoomManager) *GRPCServer {
	s := &GRPCServer{
		cfg:         cfg,
		roomManager: rm,
	}

	opts := []grpc.ServerOption{
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    30 * time.Second,
			Timeout: 10 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             10 * time.Second,
			PermitWithoutStream: false,
		}),
		grpc.MaxConcurrentStreams(100),
	}

	if cfg.Auth.Enabled {
		verifier := auth.NewJWTVerifier(cfg.Auth.Secret)
		s.verifier = verifier
		opts = append(opts, grpc.StreamInterceptor(authStreamInterceptor(verifier)))
	}

	s.server = grpc.NewServer(opts...)
	signalingv1.RegisterSignalingServiceServer(s.server, s)

	return s
}

// Start listens on cfg.GRPCAddr and serves gRPC requests until ctx is cancelled.
// It blocks until the server has stopped.
func (s *GRPCServer) Start(ctx context.Context) error {
	lis, err := net.Listen("tcp", s.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("grpc: listen on %s: %w", s.cfg.GRPCAddr, err)
	}

	errCh := make(chan error, 1)
	go func() {
		if err := s.server.Serve(lis); err != nil {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		s.server.GracefulStop()
		return nil
	case err := <-errCh:
		return err
	}
}

// newSafeSend returns a goroutine-safe wrapper around stream.Send.
// gRPC does not allow concurrent Send calls; the SendMessage callback passed to
// room.Peer may be invoked from WebRTC callbacks on arbitrary goroutines.
func newSafeSend(
	stream grpc.BidiStreamingServer[signalingv1.SignalingRequest, signalingv1.SignalingResponse],
) func(*signalingv1.SignalingResponse) error {
	var mu sync.Mutex
	return func(resp *signalingv1.SignalingResponse) error {
		mu.Lock()
		defer mu.Unlock()
		return stream.Send(resp)
	}
}

// newSendMsg composes convertToProtoResponse with a safe send function to
// produce a func(signaling.SignalingMessage) error suitable for room.Peer.SendMessage.
func newSendMsg(
	safeSend func(*signalingv1.SignalingResponse) error,
) func(signaling.SignalingMessage) error {
	return func(msg signaling.SignalingMessage) error {
		resp, err := convertToProtoResponse(msg)
		if err != nil {
			return err
		}
		return safeSend(resp)
	}
}
