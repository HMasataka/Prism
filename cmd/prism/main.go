package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	roomManager := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, roomManager)

	slog.Info("starting prism server", "addr", cfg.Addr)
	if err := srv.Start(ctx); err != nil {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
	slog.Info("server stopped")
}
