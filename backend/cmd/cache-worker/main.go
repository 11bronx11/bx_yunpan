package main

import (
	"context"
	"github.com/11bronx11/bx_yunpan/backend/internal/bootstrap"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/logging"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	role := os.Getenv("APP_ROLE")
	if role != "ai-cache-worker" {
		role = "cache-worker"
	}
	cfg, err := config.LoadForRole(role)
	if err != nil {
		slog.Error("cache worker config invalid", "error", err)
		os.Exit(1)
	}
	logger := logging.New(cfg.App.LogLevel, cfg.App.Env).With("process", role, "instance_id", cfg.App.InstanceID)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := bootstrap.RunAsync(ctx, cfg, logger, role); err != nil && ctx.Err() == nil {
		logger.Error("cache worker stopped", "error", err)
		os.Exit(1)
	}
}
