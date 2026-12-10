package bootstrap

import (
	"context"
	"errors"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/cachejobs"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dependencies"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"log/slog"
)

func newReadCache(db *gorm.DB, r redis.UniversalClient, cfg config.Config) *readcache.Cache {
	c := cfg.ReadCache
	return readcache.New(db, r, readcache.Options{Enabled: c.Enabled, ProofTTL: c.ProofTTL, FillTimeout: c.FillTimeout, RedisBudget: c.RedisBudget, ControlLease: c.ControlLease, ClockMargin: c.ClockMargin, FallbackConcurrency: c.FallbackConcurrency})
}
func runCacheWorker(ctx context.Context, cfg config.Config, deps *dependencies.AsyncSet, s *asynccontrol.Store, broker *asynccontrol.Broker, logger *slog.Logger, role string) error {
	client := redis.NewClient(&redis.Options{Addr: cfg.Redis.CacheAddr, Password: cfg.Redis.CachePassword, DB: cfg.Redis.CacheDB, MaxRetries: -1, PoolSize: 4, ContextTimeoutEnabled: true, DialTimeout: cfg.ReadCache.RedisBudget, ReadTimeout: cfg.ReadCache.RedisBudget, WriteTimeout: cfg.ReadCache.RedisBudget, PoolTimeout: cfg.ReadCache.RedisBudget})
	defer client.Close()
	domain, queue := "core", asynccontrol.CoreCacheQueue
	cache := newReadCache(deps.Read, client, cfg)
	source := cachejobs.Source{Read: deps.Read, Write: deps.Business, Cache: cache}
	if role == "ai-cache-worker" {
		domain, queue = "ai", asynccontrol.AICacheQueue
		source.Observe = cachejobs.ObserveAI
	}
	cache.DomainName = domain
	if err := cache.Renew(ctx); err != nil {
		return err
	}
	worker := &cachejobs.Worker{Sources: map[string]cachejobs.Source{domain: source}}
	cacheCtx, background := newBackgroundGroup(ctx)
	defer background.Close()
	background.Go(func() { cache.Run(cacheCtx) })
	return s.RunDirectWorker(ctx, broker, queue, cfg.Async.Concurrency, worker, func(e error) bool {
		return errors.Is(e, asynccontrol.ErrInvalid)
	}, logger)
}
