package turn_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	internalturn "github.com/HMasataka/Prism/internal/turn"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/pion/turn/v4"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func newTestConfig(t *testing.T) *config.TURNConfig {
	t.Helper()
	return &config.TURNConfig{
		Addr:       "127.0.0.1:0",
		Realm:      "test.prism",
		AuthSecret: "test-secret",
		PublicIP:   "127.0.0.1",
		MinPort:    49152,
		MaxPort:    65535,
	}
}

func TestTURNServerStartStop(t *testing.T) {
	cfg := newTestConfig(t)
	srv, err := internalturn.NewTURNServer(cfg)
	if err != nil {
		t.Fatalf("NewTURNServer: %v", err)
	}

	port := srv.Port()
	if port == 0 {
		t.Fatal("expected non-zero port")
	}

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- srv.Start(ctx)
	}()

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server to stop")
	}
}

func TestTURNAuthValid(t *testing.T) {
	cfg := newTestConfig(t)
	srv, err := internalturn.NewTURNServer(cfg)
	if err != nil {
		t.Fatalf("NewTURNServer: %v", err)
	}
	defer func() {
		if err := srv.Close(); err != nil {
			t.Logf("Close: %v", err)
		}
	}()

	port := srv.Port()
	turnAddr := fmt.Sprintf("127.0.0.1:%d", port)

	// Generate valid TURN REST API credentials.
	username, password, err := turn.GenerateLongTermTURNRESTCredentials(cfg.AuthSecret, "testuser", time.Hour)
	if err != nil {
		t.Fatalf("GenerateLongTermTURNRESTCredentials: %v", err)
	}

	// Create a client UDP connection.
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0") //nolint:noctx
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer conn.Close()

	client, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: turnAddr,
		Username:       username,
		Password:       password,
		Realm:          cfg.Realm,
		Conn:           conn,
	})
	if err != nil {
		t.Fatalf("turn.NewClient: %v", err)
	}
	defer client.Close()

	if err := client.Listen(); err != nil {
		t.Fatalf("client.Listen: %v", err)
	}

	relayConn, err := client.Allocate()
	if err != nil {
		t.Fatalf("Allocate with valid credentials failed: %v", err)
	}
	defer relayConn.Close()
}

func TestTURNAuthExpired(t *testing.T) {
	cfg := newTestConfig(t)
	srv, err := internalturn.NewTURNServer(cfg)
	if err != nil {
		t.Fatalf("NewTURNServer: %v", err)
	}
	defer func() {
		if err := srv.Close(); err != nil {
			t.Logf("Close: %v", err)
		}
	}()

	port := srv.Port()
	turnAddr := fmt.Sprintf("127.0.0.1:%d", port)

	// Generate credentials with a negative TTL so the timestamp is already in the past.
	username, password, err := turn.GenerateLongTermTURNRESTCredentials(cfg.AuthSecret, "testuser", -time.Second)
	if err != nil {
		t.Fatalf("GenerateLongTermTURNRESTCredentials: %v", err)
	}

	conn, err := net.ListenPacket("udp4", "127.0.0.1:0") //nolint:noctx
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer conn.Close()

	client, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: turnAddr,
		Username:       username,
		Password:       password,
		Realm:          cfg.Realm,
		Conn:           conn,
		// Short RTO to fail quickly.
		RTO: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("turn.NewClient: %v", err)
	}
	defer client.Close()

	if err := client.Listen(); err != nil {
		t.Fatalf("client.Listen: %v", err)
	}

	_, err = client.Allocate()
	if err == nil {
		t.Fatal("expected Allocate to fail with expired credentials, but it succeeded")
	}
}

func TestTURNAuthInvalid(t *testing.T) {
	cfg := newTestConfig(t)
	srv, err := internalturn.NewTURNServer(cfg)
	if err != nil {
		t.Fatalf("NewTURNServer: %v", err)
	}
	defer func() {
		if err := srv.Close(); err != nil {
			t.Logf("Close: %v", err)
		}
	}()

	port := srv.Port()
	turnAddr := fmt.Sprintf("127.0.0.1:%d", port)

	// Generate credentials with the wrong secret.
	username, password, err := turn.GenerateLongTermTURNRESTCredentials("wrong-secret", "testuser", time.Hour)
	if err != nil {
		t.Fatalf("GenerateLongTermTURNRESTCredentials: %v", err)
	}

	conn, err := net.ListenPacket("udp4", "127.0.0.1:0") //nolint:noctx
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer conn.Close()

	client, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: turnAddr,
		Username:       username,
		Password:       password,
		Realm:          cfg.Realm,
		Conn:           conn,
		// Short RTO to fail quickly.
		RTO: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("turn.NewClient: %v", err)
	}
	defer client.Close()

	if err := client.Listen(); err != nil {
		t.Fatalf("client.Listen: %v", err)
	}

	_, err = client.Allocate()
	if err == nil {
		t.Fatal("expected Allocate to fail with invalid credentials, but it succeeded")
	}
}
