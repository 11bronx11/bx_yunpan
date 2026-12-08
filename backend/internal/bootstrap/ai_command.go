package bootstrap

import (
	"context"
	"log/slog"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/core"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func newIndexNotifier(cfg config.Config, db *gorm.DB) (*core.IndexNotifier, func(), error) {
	key, err := serviceauth.Private(cfg.AISplit.ProcessingSigningSeed)
	if err != nil {
		return nil, nil, err
	}
	conn, release, err := internalClient(cfg, "ai-command-v2", cfg.AISplit.CommandTarget, cfg.AISplit.CommandToken)
	if err != nil {
		return nil, nil, err
	}
	return &core.IndexNotifier{DB: db, Client: pbv2.NewAICommandServiceClient(conn), Key: key, Lifetime: cfg.Async.TaskLifetime}, func() {
		_ = conn.Close()
		release()
	}, nil
}

func indexAfterCommit(notifier *core.IndexNotifier, logger *slog.Logger, registerer prometheus.Registerer) func(context.Context, uuid.UUID, int64) {
	// Upload success can proceed if the command target is slow or unavailable.
	// Bound extra work across concurrent HTTP requests and worker deliveries.
	slots := make(chan struct{}, 4)
	counts := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "bx_ai_index_notifications_total",
		Help: "Best-effort indexing notifications after Core commits an upload."}, []string{"result"})
	if registerer != nil {
		registerer.MustRegister(counts)
	}
	return func(parent context.Context, object uuid.UUID, generation int64) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			counts.WithLabelValues("busy").Inc()
			logger.Warn("AI index notification skipped", "object_id", object, "content_generation", generation, "reason", "busy")
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), time.Second)
		defer cancel()
		if err := notifier.EnsureIndex(ctx, object, generation); err != nil {
			counts.WithLabelValues("failed").Inc()
			logger.Warn("AI index notification failed", "object_id", object, "content_generation", generation, "code", status.Code(err))
			return
		}
		counts.WithLabelValues("sent").Inc()
	}
}
