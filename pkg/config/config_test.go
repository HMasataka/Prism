package config_test

import (
	"testing"
	"time"

	"github.com/HMasataka/Prism/pkg/config"
)

// TestDefaultConfig_Addr verifies that DefaultConfig sets the default address.
func TestDefaultConfig_Addr(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()

	// Then: Addr is ":8080".
	if cfg.Addr != ":8080" {
		t.Errorf("Addr: got %q, want %q", cfg.Addr, ":8080")
	}
}

// TestDefaultConfig_ICEServers_NotEmpty verifies that DefaultConfig includes
// at least one ICE server.
func TestDefaultConfig_ICEServers_NotEmpty(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()

	// Then: ICEServers is not empty.
	if len(cfg.ICEServers) == 0 {
		t.Error("expected at least one ICE server in default config, got none")
	}
}

// TestDefaultConfig_ICEServers_ContainsGoogleSTUN verifies that the default
// ICE server list includes the Google STUN server URL.
func TestDefaultConfig_ICEServers_ContainsGoogleSTUN(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()

	// Then: the first ICE server contains the Google STUN URL.
	const wantURL = "stun:stun.l.google.com:19302"
	for _, server := range cfg.ICEServers {
		for _, u := range server.URLs {
			if u == wantURL {
				return // found
			}
		}
	}
	t.Errorf("expected ICE servers to contain %q, but it was not found", wantURL)
}

// TestDefaultConfig_AllDefaults verifies all default values at once using a
// table-driven approach.
func TestDefaultConfig_AllDefaults(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()

	tests := []struct {
		name string
		got  interface{}
		want interface{}
	}{
		{"Addr", cfg.Addr, ":8080"},
		{"ICEServers count", len(cfg.ICEServers), 1},
		{"ICEServers[0].URLs count", len(cfg.ICEServers[0].URLs), 1},
		{"ICEServers[0].URLs[0]", cfg.ICEServers[0].URLs[0], "stun:stun.l.google.com:19302"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Then: the value matches the expected default.
			if tc.got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, tc.got, tc.want)
			}
		})
	}
}

// TestDefaultConfig_Cascade verifies that DefaultConfig populates CascadeConfig
// with the documented default values.
func TestDefaultConfig_Cascade(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()
	cascade := cfg.Cascade

	tests := []struct {
		name string
		got  interface{}
		want interface{}
	}{
		{"Cascade.Enabled", cascade.Enabled, false},
		{"Cascade.HeartbeatInterval", cascade.HeartbeatInterval, 5 * time.Second},
		{"Cascade.NodeTimeout", cascade.NodeTimeout, 15 * time.Second},
		{"Cascade.ReconnectBackoff", cascade.ReconnectBackoff, 1 * time.Second},
		{"Cascade.MaxReconnectBackoff", cascade.MaxReconnectBackoff, 30 * time.Second},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Then: the value matches the expected default.
			if tc.got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, tc.got, tc.want)
			}
		})
	}
}

// TestDefaultConfig_TURN verifies that DefaultConfig populates TURNConfig with
// the documented default values.
func TestDefaultConfig_TURN(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()
	turn := cfg.TURN

	tests := []struct {
		name string
		got  interface{}
		want interface{}
	}{
		{"TURN.Addr", turn.Addr, ":3478"},
		{"TURN.Realm", turn.Realm, "prism"},
		{"TURN.MinPort", turn.MinPort, uint16(49152)},
		{"TURN.MaxPort", turn.MaxPort, uint16(65535)},
		{"TURN.CredentialTTL", turn.CredentialTTL, 24 * time.Hour},
		{"TURN.AuthSecret", turn.AuthSecret, ""},
		{"TURN.PublicIP", turn.PublicIP, ""},
		{"TURN.URL", turn.URL, ""},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Then: the value matches the expected default.
			if tc.got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, tc.got, tc.want)
			}
		})
	}
}

// TestDefaultConfig_BWE verifies that DefaultConfig populates BWEConfig with
// the documented default values.
func TestDefaultConfig_BWE(t *testing.T) {
	// Given/When: DefaultConfig is called.
	cfg := config.DefaultConfig()
	bwe := cfg.BWE

	tests := []struct {
		name string
		got  interface{}
		want interface{}
	}{
		{"BWE.Enabled", bwe.Enabled, false},
		{"BWE.InitialBitrate", bwe.InitialBitrate, 1_000_000},
		{"BWE.MinBitrate", bwe.MinBitrate, 50_000},
		{"BWE.MaxBitrate", bwe.MaxBitrate, 50_000_000},
		{"BWE.HysteresisUp", bwe.HysteresisUp, 1.2},
		{"BWE.HysteresisDown", bwe.HysteresisDown, 0.8},
		{"BWE.MinHoldDuration", bwe.MinHoldDuration, 2 * time.Second},
		{"BWE.ProbeWindow", bwe.ProbeWindow, 1 * time.Second},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Then: the value matches the expected default.
			if tc.got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, tc.got, tc.want)
			}
		})
	}
}
