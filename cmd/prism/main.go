package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/HMasataka/Prism/internal/cascade"
	grpcserver "github.com/HMasataka/Prism/internal/grpc"
	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/server"
	"github.com/HMasataka/Prism/pkg/config"
)

func main() {
	cfg := config.DefaultConfig()

	// Override configuration from environment variables.
	if addr := os.Getenv("PRISM_ADDR"); addr != "" {
		cfg.Addr = addr
	}
	if authEnabled := os.Getenv("PRISM_AUTH_ENABLED"); authEnabled != "" {
		cfg.Auth.Enabled = authEnabled == "true"
	}
	if authSecret := os.Getenv("PRISM_AUTH_SECRET"); authSecret != "" {
		cfg.Auth.Secret = authSecret
	}
	if grpcAddr := os.Getenv("PRISM_GRPC_ADDR"); grpcAddr != "" {
		cfg.GRPCAddr = grpcAddr
	}
	if iceURL := os.Getenv("PRISM_ICE_URL"); iceURL != "" {
		cfg.ICEServers = []config.ICEServer{{
			URLs:       []string{iceURL},
			Username:   os.Getenv("PRISM_ICE_USERNAME"),
			Credential: os.Getenv("PRISM_ICE_CREDENTIAL"),
		}}
	}
	if v := os.Getenv("PRISM_CASCADE_ENABLED"); v != "" {
		cfg.Cascade.Enabled = v == "true"
	}
	if v := os.Getenv("PRISM_CASCADE_LISTEN_ADDR"); v != "" {
		cfg.Cascade.ListenAddr = v
	}
	if v := os.Getenv("PRISM_CASCADE_PEER_URLS"); v != "" {
		cfg.Cascade.PeerURLs = strings.Split(v, ",")
	}
	if v := os.Getenv("PRISM_CASCADE_SHARED_SECRET"); v != "" {
		cfg.Cascade.SharedSecret = v
	}
	if v := os.Getenv("PRISM_TURN_AUTH_SECRET"); v != "" {
		cfg.TURN.AuthSecret = v
	}
	if v := os.Getenv("PRISM_TURN_CREDENTIAL_TTL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.TURN.CredentialTTL = d
		}
	}
	if v := os.Getenv("PRISM_TURN_URL"); v != "" {
		cfg.TURN.URL = v
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	roomManager := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, roomManager)

	errCh := make(chan error, 3)

	slog.Info("starting prism server", "addr", cfg.Addr)
	go func() {
		if err := srv.Start(ctx); err != nil {
			errCh <- err
		} else {
			errCh <- nil
		}
	}()

	serverCount := 1
	if cfg.GRPCAddr != "" {
		grpcSrv := grpcserver.NewGRPCServer(&cfg, roomManager)
		slog.Info("starting gRPC server", "addr", cfg.GRPCAddr)
		go func() {
			if err := grpcSrv.Start(ctx); err != nil {
				errCh <- err
			} else {
				errCh <- nil
			}
		}()
		serverCount++
	}

	var cm *cascade.CascadeManager
	if cfg.Cascade.Enabled {
		cm = cascade.NewCascadeManager(&cfg.Cascade, roomManager)
		roomManager.SetCascadeNotifier(cm)
		slog.Info("starting cascade relay", "listenAddr", cfg.Cascade.ListenAddr)
		go func() {
			if err := cm.Start(ctx); err != nil {
				errCh <- err
			} else {
				errCh <- nil
			}
		}()
		serverCount++
	}

	var exitCode int
	for i := 0; i < serverCount; i++ {
		if err := <-errCh; err != nil {
			slog.Error("server error", "error", err)
			stop()
			exitCode = 1
		}
	}

	if cm != nil {
		cm.Stop()
	}

	slog.Info("server stopped")
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}
