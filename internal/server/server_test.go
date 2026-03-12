package server

import (
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/pkg/config"
)

func TestBuildICEServerPayload_WithoutTURN(t *testing.T) {
	cfg := config.DefaultConfig()
	// DefaultConfig has a STUN server and no TURN secret; TURN entry must not be added.
	rm := room.NewRoomManager(&cfg)
	s := NewServer(&cfg, rm)

	servers := s.buildICEServerPayload("peer-1")

	if got, want := len(servers), len(cfg.ICEServers); got != want {
		t.Fatalf("buildICEServerPayload without TURN: got %d servers, want %d", got, want)
	}
	for i, srv := range servers {
		if len(srv.URLs) == 0 {
			t.Errorf("server[%d]: empty URLs", i)
		}
	}
}

func TestBuildICEServerPayload_WithTURN(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.TURN.AuthSecret = "test-secret"
	cfg.TURN.URL = "turn:127.0.0.1:3478"
	cfg.TURN.CredentialTTL = time.Hour

	rm := room.NewRoomManager(&cfg)
	s := NewServer(&cfg, rm)

	const participantID = "peer-abc"
	servers := s.buildICEServerPayload(participantID)

	// Expect static ICE servers plus one TURN entry.
	want := len(cfg.ICEServers) + 1
	if got := len(servers); got != want {
		t.Fatalf("buildICEServerPayload with TURN: got %d servers, want %d", got, want)
	}

	// The last entry must be the TURN server with credentials.
	turnEntry := servers[len(servers)-1]
	if len(turnEntry.URLs) == 0 || turnEntry.URLs[0] != cfg.TURN.URL {
		t.Errorf("TURN URL: got %v, want %q", turnEntry.URLs, cfg.TURN.URL)
	}
	if turnEntry.Username == "" {
		t.Error("TURN entry: username must not be empty")
	}
	if turnEntry.Credential == "" {
		t.Error("TURN entry: credential must not be empty")
	}
}
