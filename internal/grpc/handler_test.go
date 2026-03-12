package grpc

import (
	"context"
	"net"
	"testing"
	"time"

	signalingv1 "github.com/HMasataka/Prism/api/proto/signaling/v1"
	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/pkg/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const bufSize = 1024 * 1024

// setupGRPCServer starts an in-memory gRPC server with a fresh RoomManager.
// It returns a client connection and a cleanup function.
func setupGRPCServer(t *testing.T, cfg *config.ServerConfig) (signalingv1.SignalingServiceClient, func()) {
	t.Helper()

	rm := room.NewRoomManager(cfg)
	srv := NewGRPCServer(cfg, rm)

	lis := bufconn.Listen(bufSize)
	go func() {
		if err := srv.server.Serve(lis); err != nil {
			// Ignore "use of closed network connection" errors on cleanup.
			t.Logf("grpc server stopped: %v", err)
		}
	}()

	dialOpts := []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	}

	//nolint:staticcheck // NewClient is the recommended API; DialContext is kept for compatibility with bufconn
	conn, err := grpc.NewClient("passthrough:///bufnet", dialOpts...)
	if err != nil {
		t.Fatalf("setupGRPCServer: dial failed: %v", err)
	}

	client := signalingv1.NewSignalingServiceClient(conn)
	cleanup := func() {
		conn.Close()
		srv.server.Stop()
		lis.Close()
	}
	return client, cleanup
}

// setupGRPCServerWithAuth starts a gRPC server with JWT auth enabled.
func setupGRPCServerWithAuth(t *testing.T, secret string) (signalingv1.SignalingServiceClient, func()) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	cfg.Auth.Secret = secret
	return setupGRPCServer(t, &cfg)
}

// recvWithTimeout reads one message from a stream with a timeout.
func recvWithTimeout(t *testing.T, stream grpc.BidiStreamingClient[signalingv1.SignalingRequest, signalingv1.SignalingResponse], timeout time.Duration) (*signalingv1.SignalingResponse, error) {
	t.Helper()
	ch := make(chan struct {
		resp *signalingv1.SignalingResponse
		err  error
	}, 1)
	go func() {
		resp, err := stream.Recv()
		ch <- struct {
			resp *signalingv1.SignalingResponse
			err  error
		}{resp, err}
	}()
	select {
	case res := <-ch:
		return res.resp, res.err
	case <-time.After(timeout):
		t.Fatal("recvWithTimeout: timed out waiting for message")
		return nil, nil
	}
}

// sendJoin sends a JoinRequest over the stream.
func sendJoin(t *testing.T, stream grpc.BidiStreamingClient[signalingv1.SignalingRequest, signalingv1.SignalingResponse], roomID string) {
	t.Helper()
	err := stream.Send(&signalingv1.SignalingRequest{
		Message: &signalingv1.SignalingRequest_Join{
			Join: &signalingv1.JoinRequest{RoomId: roomID},
		},
	})
	if err != nil {
		t.Fatalf("sendJoin: send failed: %v", err)
	}
}

// TestGRPC_JoinFlow verifies that two peers joining the same room causes a
// peer_joined notification to be sent to the first peer.
func TestGRPC_JoinFlow(t *testing.T) {
	cfg := config.DefaultConfig()
	client, cleanup := setupGRPCServer(t, &cfg)
	defer cleanup()

	ctx1, cancel1 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel1()
	stream1, err := client.Signaling(ctx1)
	if err != nil {
		t.Fatalf("Signaling: %v", err)
	}
	sendJoin(t, stream1, "room-test")

	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	stream2, err := client.Signaling(ctx2)
	if err != nil {
		t.Fatalf("Signaling: %v", err)
	}
	sendJoin(t, stream2, "room-test")

	// First peer should receive a peer_joined notification.
	resp, err := recvWithTimeout(t, stream1, 5*time.Second)
	if err != nil {
		t.Fatalf("recv peer_joined: %v", err)
	}
	peerEvt, ok := resp.Message.(*signalingv1.SignalingResponse_Peer)
	if !ok {
		t.Fatalf("expected Peer event, got %T", resp.Message)
	}
	if peerEvt.Peer.GetEventType() != "peer_joined" {
		t.Errorf("expected peer_joined event, got %q", peerEvt.Peer.GetEventType())
	}
	if peerEvt.Peer.GetPeerId() == "" {
		t.Error("expected non-empty peerID in peer_joined event")
	}
}

// TestGRPC_JoinWithAuth verifies that a valid token allows joining and an
// invalid token results in Unauthenticated.
func TestGRPC_JoinWithAuth(t *testing.T) {
	const secret = "test-auth-secret"
	client, cleanup := setupGRPCServerWithAuth(t, secret)
	defer cleanup()

	// Valid token: should allow stream to be established.
	validToken := makeToken(t, "room-auth", "p1", true)
	md := metadata.Pairs("authorization", "Bearer "+validToken)
	ctx := metadata.NewOutgoingContext(context.Background(), md)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	stream, err := client.Signaling(ctx)
	if err != nil {
		t.Fatalf("Signaling with valid token: %v", err)
	}
	sendJoin(t, stream, "room-auth")
	// No error expected; stream established successfully.
	_ = stream.CloseSend()

	// Invalid token: stream should fail with Unauthenticated.
	ctxBad, cancelBad := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelBad()
	mdBad := metadata.Pairs("authorization", "Bearer invalid.token")
	ctxBad = metadata.NewOutgoingContext(ctxBad, mdBad)

	streamBad, err := client.Signaling(ctxBad)
	if err != nil {
		// Some implementations reject immediately at stream creation.
		st, ok := status.FromError(err)
		if !ok || st.Code() != codes.Unauthenticated {
			t.Fatalf("expected Unauthenticated error, got: %v", err)
		}
		return
	}
	// Otherwise, the interceptor rejects on first recv.
	sendJoin(t, streamBad, "room-auth")
	_, recvErr := recvWithTimeout(t, streamBad, 3*time.Second)
	if recvErr == nil {
		t.Fatal("expected error for invalid token, got nil")
	}
	st, ok := status.FromError(recvErr)
	if !ok || st.Code() != codes.Unauthenticated {
		t.Errorf("expected Unauthenticated, got %v", recvErr)
	}
}

// TestGRPC_NotJoinedError verifies that sending an offer before joining
// results in a not_joined error message (stream stays open).
func TestGRPC_NotJoinedError(t *testing.T) {
	cfg := config.DefaultConfig()
	client, cleanup := setupGRPCServer(t, &cfg)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	stream, err := client.Signaling(ctx)
	if err != nil {
		t.Fatalf("Signaling: %v", err)
	}

	// Send offer without joining first.
	err = stream.Send(&signalingv1.SignalingRequest{
		Message: &signalingv1.SignalingRequest_Sdp{
			Sdp: &signalingv1.SDPMessage{
				Sdp:    "v=0",
				Type:   "offer",
				Target: "publisher",
			},
		},
	})
	if err != nil {
		t.Fatalf("send offer: %v", err)
	}

	resp, err := recvWithTimeout(t, stream, 5*time.Second)
	if err != nil {
		t.Fatalf("recv error response: %v", err)
	}
	errMsg, ok := resp.Message.(*signalingv1.SignalingResponse_Error)
	if !ok {
		t.Fatalf("expected Error message, got %T", resp.Message)
	}
	if errMsg.Error.GetCode() != "not_joined" {
		t.Errorf("expected not_joined error, got %q", errMsg.Error.GetCode())
	}

	// Stream should still be alive: send another message to confirm.
	err = stream.Send(&signalingv1.SignalingRequest{
		Message: &signalingv1.SignalingRequest_Sdp{
			Sdp: &signalingv1.SDPMessage{Sdp: "v=0", Type: "offer", Target: "publisher"},
		},
	})
	if err != nil {
		t.Errorf("stream should still be alive after not_joined error, but send failed: %v", err)
	}
}

// TestGRPC_DuplicateJoin verifies that joining a room twice on the same stream
// results in an already_joined error while the stream remains open.
func TestGRPC_DuplicateJoin(t *testing.T) {
	cfg := config.DefaultConfig()
	client, cleanup := setupGRPCServer(t, &cfg)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	stream, err := client.Signaling(ctx)
	if err != nil {
		t.Fatalf("Signaling: %v", err)
	}

	sendJoin(t, stream, "room-dup")

	// Attempt a second join on the same stream.
	sendJoin(t, stream, "room-dup")

	resp, err := recvWithTimeout(t, stream, 5*time.Second)
	if err != nil {
		t.Fatalf("recv already_joined error: %v", err)
	}
	errMsg, ok := resp.Message.(*signalingv1.SignalingResponse_Error)
	if !ok {
		t.Fatalf("expected Error message, got %T", resp.Message)
	}
	if errMsg.Error.GetCode() != "already_joined" {
		t.Errorf("expected already_joined error, got %q", errMsg.Error.GetCode())
	}

	// Stream should remain alive after duplicate join error.
	err = stream.Send(&signalingv1.SignalingRequest{
		Message: &signalingv1.SignalingRequest_Candidate{
			Candidate: &signalingv1.CandidateMessage{
				Candidate: "candidate:0",
				Target:    "publisher",
			},
		},
	})
	if err != nil {
		t.Errorf("stream should be alive after already_joined error, but send failed: %v", err)
	}
}

// TestGRPC_StreamDisconnectCleanup verifies that when a stream disconnects,
// the peer is removed from the room.
func TestGRPC_StreamDisconnectCleanup(t *testing.T) {
	cfg := config.DefaultConfig()
	rm := room.NewRoomManager(&cfg)
	srv := NewGRPCServer(&cfg, rm)

	lis := bufconn.Listen(bufSize)
	go func() {
		_ = srv.server.Serve(lis)
	}()
	defer srv.server.Stop()
	defer lis.Close()

	dialOpts := []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	}
	conn, err := grpc.NewClient("passthrough:///bufnet", dialOpts...)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	client := signalingv1.NewSignalingServiceClient(conn)

	// Join the room with a cancellable context so we can simulate disconnection.
	streamCtx, streamCancel := context.WithTimeout(context.Background(), 10*time.Second)

	stream, err := client.Signaling(streamCtx)
	if err != nil {
		streamCancel()
		t.Fatalf("Signaling: %v", err)
	}

	const roomID = "room-disconnect"
	sendJoin(t, stream, roomID)

	// Give the server time to process the join.
	time.Sleep(100 * time.Millisecond)

	// Verify the room has one peer.
	info, ok := rm.GetRoom(roomID)
	if !ok {
		streamCancel()
		t.Fatal("room not found after join")
	}
	if info.PeerCount != 1 {
		streamCancel()
		t.Errorf("expected 1 peer in room after join, got %d", info.PeerCount)
	}

	// Cancel the stream context to simulate client disconnection.
	streamCancel()

	// Wait for the server to process the disconnection.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ri, exists := rm.GetRoom(roomID)
		if !exists || ri.PeerCount == 0 {
			return // success
		}
		time.Sleep(50 * time.Millisecond)
	}

	ri, exists := rm.GetRoom(roomID)
	if exists && ri.PeerCount > 0 {
		t.Errorf("expected peer to be removed after stream disconnect, but room has %d peer(s)", ri.PeerCount)
	}
}
