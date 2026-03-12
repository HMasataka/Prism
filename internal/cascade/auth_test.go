package cascade_test

import (
	"context"
	"net"
	"testing"

	cascadev1 "github.com/HMasataka/Prism/api/proto/cascade/v1"
	"github.com/HMasataka/Prism/internal/cascade"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const bufSize = 1024 * 1024

// echoServer is a minimal CascadeServiceServer that echoes back the first
// received message and then closes the stream.
type echoServer struct {
	cascadev1.UnimplementedCascadeServiceServer
}

func (e *echoServer) Relay(stream grpc.BidiStreamingServer[cascadev1.CascadeMessage, cascadev1.CascadeMessage]) error {
	msg, err := stream.Recv()
	if err != nil {
		return err
	}
	return stream.Send(msg)
}

func newAuthTestServer(t *testing.T, secret string) *bufconn.Listener {
	t.Helper()
	lis := bufconn.Listen(bufSize)
	srv := grpc.NewServer(
		grpc.StreamInterceptor(cascade.CascadeAuthStreamInterceptor(secret)),
	)
	cascadev1.RegisterCascadeServiceServer(srv, &echoServer{})
	t.Cleanup(func() { srv.Stop() })
	go func() { _ = srv.Serve(lis) }()
	return lis
}

func dialBufconn(t *testing.T, lis *bufconn.Listener, opts ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	base := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
	}
	conn, err := grpc.NewClient("passthrough:///bufnet", append(base, opts...)...)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func sendPing(t *testing.T, conn *grpc.ClientConn) error {
	t.Helper()
	client := cascadev1.NewCascadeServiceClient(conn)
	stream, err := client.Relay(context.Background())
	if err != nil {
		return err
	}
	msg := &cascadev1.CascadeMessage{
		Payload: &cascadev1.CascadeMessage_Heartbeat{
			Heartbeat: &cascadev1.Heartbeat{NodeId: "test"},
		},
	}
	if err := stream.Send(msg); err != nil {
		return err
	}
	_, err = stream.Recv()
	return err
}

func TestCascadeAuthStreamInterceptor_CorrectSecret(t *testing.T) {
	const secret = "super-secret"
	lis := newAuthTestServer(t, secret)
	creds := cascade.CascadeCredentials{Secret: secret}
	conn := dialBufconn(t, lis, grpc.WithPerRPCCredentials(creds))

	if err := sendPing(t, conn); err != nil {
		t.Fatalf("expected success with correct secret, got: %v", err)
	}
}

func TestCascadeAuthStreamInterceptor_WrongSecret(t *testing.T) {
	const secret = "super-secret"
	lis := newAuthTestServer(t, secret)
	creds := cascade.CascadeCredentials{Secret: "wrong-secret"}
	conn := dialBufconn(t, lis, grpc.WithPerRPCCredentials(creds))

	err := sendPing(t, conn)
	if err == nil {
		t.Fatal("expected error with wrong secret, got nil")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got: %v", err)
	}
	if st.Code() != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got: %v", st.Code())
	}
}

func TestCascadeAuthStreamInterceptor_MissingSecret(t *testing.T) {
	const secret = "super-secret"
	lis := newAuthTestServer(t, secret)
	// No credentials provided.
	conn := dialBufconn(t, lis)

	err := sendPing(t, conn)
	if err == nil {
		t.Fatal("expected error with missing secret, got nil")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got: %v", err)
	}
	if st.Code() != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got: %v", st.Code())
	}
}

func TestCascadeAuthStreamInterceptor_EmptySecret_Skips(t *testing.T) {
	// Empty secret means auth is disabled.
	lis := newAuthTestServer(t, "")
	// No credentials provided, should still succeed.
	conn := dialBufconn(t, lis)

	if err := sendPing(t, conn); err != nil {
		t.Fatalf("expected success when secret is empty (auth disabled), got: %v", err)
	}
}

func TestCascadeCredentials_RequireTransportSecurity(t *testing.T) {
	creds := cascade.CascadeCredentials{Secret: "s"}
	if creds.RequireTransportSecurity() {
		t.Fatal("RequireTransportSecurity must return false")
	}
}

func TestCascadeCredentials_GetRequestMetadata(t *testing.T) {
	creds := cascade.CascadeCredentials{Secret: "mysecret"}
	md, err := creds.GetRequestMetadata(context.Background())
	if err != nil {
		t.Fatalf("GetRequestMetadata: %v", err)
	}
	if got := md["x-cascade-secret"]; got != "mysecret" {
		t.Fatalf("expected x-cascade-secret=mysecret, got %q", got)
	}
}

