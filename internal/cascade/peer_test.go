package cascade_test

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	cascadev1 "github.com/HMasataka/Prism/api/proto/cascade/v1"
	"github.com/HMasataka/Prism/internal/cascade"
	"github.com/HMasataka/Prism/pkg/config"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// relayEchoServer echoes every received message back to the sender.
type relayEchoServer struct {
	cascadev1.UnimplementedCascadeServiceServer
}

func (r *relayEchoServer) Relay(stream grpc.BidiStreamingServer[cascadev1.CascadeMessage, cascadev1.CascadeMessage]) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			return nil
		}
		if err := stream.Send(msg); err != nil {
			return err
		}
	}
}

func newEchoServer(t *testing.T) *bufconn.Listener {
	t.Helper()
	lis := bufconn.Listen(bufSize)
	srv := grpc.NewServer()
	cascadev1.RegisterCascadeServiceServer(srv, &relayEchoServer{})
	t.Cleanup(func() { srv.Stop() })
	go func() { _ = srv.Serve(lis) }()
	return lis
}

func bufconnDialOpts(lis *bufconn.Listener) []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
	}
}

func TestCascadePeer_ConnectSendReceive(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("google.golang.org/grpc/test/bufconn.(*Listener).Accept"))

	lis := newEchoServer(t)
	cfg := &config.CascadeConfig{}
	peer := cascade.NewCascadePeer("passthrough:///bufnet", cfg)
	defer peer.Close()

	var (
		mu      sync.Mutex
		gotHB   *cascadev1.Heartbeat
		hbReady = make(chan struct{})
	)
	peer.OnHeartbeat = func(hb *cascadev1.Heartbeat) {
		mu.Lock()
		defer mu.Unlock()
		if gotHB == nil {
			gotHB = hb
			close(hbReady)
		}
	}

	if err := peer.ConnectWithOptions(context.Background(), nil, bufconnDialOpts(lis)...); err != nil {
		t.Fatalf("ConnectWithOptions: %v", err)
	}

	// Send a heartbeat and expect it to be echoed back via OnHeartbeat.
	peer.Send(&cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_Heartbeat{
			Heartbeat: &cascadev1.Heartbeat{NodeId: "node-a", Timestamp: 42},
		},
	})

	select {
	case <-hbReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for heartbeat echo")
	}

	mu.Lock()
	hb := gotHB
	mu.Unlock()

	if hb.NodeId != "node-a" {
		t.Fatalf("expected NodeId=node-a, got %q", hb.NodeId)
	}
	if hb.Timestamp != 42 {
		t.Fatalf("expected Timestamp=42, got %d", hb.Timestamp)
	}
}

func TestCascadePeer_StartHeartbeat(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("google.golang.org/grpc/test/bufconn.(*Listener).Accept"))

	lis := newEchoServer(t)
	cfg := &config.CascadeConfig{}
	peer := cascade.NewCascadePeer("passthrough:///bufnet", cfg)
	defer peer.Close()

	received := make(chan struct{}, 5)
	peer.OnHeartbeat = func(_ *cascadev1.Heartbeat) {
		select {
		case received <- struct{}{}:
		default:
		}
	}

	if err := peer.ConnectWithOptions(context.Background(), nil, bufconnDialOpts(lis)...); err != nil {
		t.Fatalf("ConnectWithOptions: %v", err)
	}

	// Start heartbeat with a very short interval.
	peer.StartHeartbeat(peer.Ctx(), 30*time.Millisecond)

	// Expect at least 2 heartbeats within 500ms.
	count := 0
	deadline := time.After(500 * time.Millisecond)
	for count < 2 {
		select {
		case <-received:
			count++
		case <-deadline:
			t.Fatalf("timed out waiting for heartbeats; got %d", count)
		}
	}
}

func TestCascadePeer_RTPPacketCallback(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("google.golang.org/grpc/test/bufconn.(*Listener).Accept"))

	lis := newEchoServer(t)
	cfg := &config.CascadeConfig{}
	peer := cascade.NewCascadePeer("passthrough:///bufnet", cfg)
	defer peer.Close()

	rtpReady := make(chan *cascadev1.RTPPacket, 1)
	peer.OnRTPPacket = func(pkt *cascadev1.RTPPacket) {
		select {
		case rtpReady <- pkt:
		default:
		}
	}

	if err := peer.ConnectWithOptions(context.Background(), nil, bufconnDialOpts(lis)...); err != nil {
		t.Fatalf("ConnectWithOptions: %v", err)
	}

	peer.Send(&cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_RtpPacket{
			RtpPacket: &cascadev1.RTPPacket{
				RoomId:  "room1",
				TrackId: "track1",
				Ssrc:    12345,
				Payload: []byte{0x01, 0x02},
			},
		},
	})

	select {
	case pkt := <-rtpReady:
		if pkt.RoomId != "room1" || pkt.TrackId != "track1" || pkt.Ssrc != 12345 {
			t.Fatalf("unexpected RTPPacket: %+v", pkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RTPPacket callback")
	}
}

func TestCascadePeer_SendDropsWhenFull(t *testing.T) {
	cfg := &config.CascadeConfig{}
	peer := cascade.NewCascadePeer("127.0.0.1:0", cfg)
	defer peer.Close()

	// sendCh has capacity 256; flood without connecting (no consumer).
	for i := 0; i < 300; i++ {
		peer.Send(&cascadev1.CascadeMessage{
			Payload: &cascadev1.CascadeMessage_Heartbeat{
				Heartbeat: &cascadev1.Heartbeat{},
			},
		})
	}
	// If we reach here without blocking, the drop logic works correctly.
}
