package bootstrap

import (
	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/core"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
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
