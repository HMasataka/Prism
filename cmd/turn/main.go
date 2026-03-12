package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	internalturn "github.com/HMasataka/Prism/internal/turn"
	"github.com/HMasataka/Prism/pkg/config"
)

func main() {
	cfg := config.DefaultConfig()

	// Override configuration from environment variables.
	if v := os.Getenv("PRISM_TURN_ADDR"); v != "" {
		cfg.TURN.Addr = v
	}
	if v := os.Getenv("PRISM_TURN_REALM"); v != "" {
		cfg.TURN.Realm = v
	}
	if v := os.Getenv("PRISM_TURN_AUTH_SECRET"); v != "" {
		cfg.TURN.AuthSecret = v
	}
	if v := os.Getenv("PRISM_TURN_PUBLIC_IP"); v != "" {
		cfg.TURN.PublicIP = v
	}
	if v := os.Getenv("PRISM_TURN_MIN_PORT"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 16); err == nil {
			cfg.TURN.MinPort = uint16(n)
		} else {
			slog.Warn("invalid PRISM_TURN_MIN_PORT, using default", "value", v, "error", err)
		}
	}
	if v := os.Getenv("PRISM_TURN_MAX_PORT"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 16); err == nil {
			cfg.TURN.MaxPort = uint16(n)
		} else {
			slog.Warn("invalid PRISM_TURN_MAX_PORT, using default", "value", v, "error", err)
		}
	}
	if v := os.Getenv("PRISM_TURN_CREDENTIAL_TTL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.TURN.CredentialTTL = d
		}
	}

	if cfg.TURN.AuthSecret == "" {
		slog.Error("PRISM_TURN_AUTH_SECRET is required but not set")
		os.Exit(1)
	}
	if cfg.TURN.PublicIP == "" {
		slog.Error("PRISM_TURN_PUBLIC_IP is required but not set")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv, err := internalturn.NewTURNServer(&cfg.TURN)
	if err != nil {
		slog.Error("failed to create TURN server", "error", err)
		os.Exit(1)
	}

	slog.Info("starting TURN server", "addr", cfg.TURN.Addr, "realm", cfg.TURN.Realm, "publicIP", cfg.TURN.PublicIP)

	if err := srv.Start(ctx); err != nil {
		slog.Error("TURN server error", "error", err)
		os.Exit(1)
	}

	slog.Info("TURN server stopped")
}
