package bootstrap

import (
	"context"
	"errors"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/cachejobs"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dependencies"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"log/slog"
	"time"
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
	consume := func(live context.Context) error {
		return s.RunDirectWorker(live, broker, queue, cfg.Async.Concurrency, worker, func(e error) bool { return errors.Is(e, asynccontrol.ErrInvalid) }, logger)
	}
	if domain == "core" {
		return consume(ctx)
	}
	return runAsyncGroup(ctx, consume, func(live context.Context) error {
		return s.RunModule(live, "ai-cache-event-retention", cfg.App.InstanceID, func(live context.Context, _ uuid.UUID) error {
			for live.Err() == nil {
				bounded, cancel := context.WithTimeout(live, 5*time.Second)
				err := cachejobs.MaintainAIEvents(bounded, source.Write, s, 100, cfg.Async.DetailRetention)
				cancel()
				if err != nil {
					return err
				}
				if !asynccontrol.Pause(live, time.Minute) {
					break
				}
			}
			return live.Err()
		}, logger)
	})
}

func runAICacheRelay(ctx context.Context, cfg config.Config, s *asynccontrol.Store, logger *slog.Logger) error {
	if !cfg.AI.Enabled {
		<-ctx.Done()
		return ctx.Err()
	}
	return runAIRelay(ctx, cfg, &asynccontrol.Relay{Control: s, Source: "ai-cache-primary", SourceTable: "ai_cache_projection_outbox", PlanDomain: asynccontrol.EffectAI, Plan: cachejobs.PlanAI}, logger)
}

func runAITaskRelay(ctx context.Context, cfg config.Config, s *asynccontrol.Store, logger *slog.Logger) error {
	if !cfg.AI.Enabled {
		<-ctx.Done()
		return ctx.Err()
	}
	return runAIRelay(ctx, cfg, &asynccontrol.Relay{Control: s, Source: "ai-task-primary", SourceTable: "ai_task_outbox", PlanDomain: asynccontrol.EffectAI}, logger)
}

func runAIRelay(ctx context.Context, cfg config.Config, relay *asynccontrol.Relay, logger *slog.Logger) error {
	sourceCfg := cfg
	sourceCfg.Postgres.MaxOpenConns = min(2, cfg.Postgres.MaxOpenConns)
	relay.ModuleName = "relay:" + relay.Source
	relay.Rows, relay.Bytes = cfg.Async.RelayRows, cfg.Async.RelayBytes
	delay := cfg.Async.PollMin
	for ctx.Err() == nil {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		db, pool, err := dependencies.OpenRoleDB(bounded, sourceCfg, cfg.Async.AIOutboxDSN, true)
		cancel()
		if err == nil {
			relay.Business = db
			err = relay.Run(ctx, cfg.App.InstanceID, cfg.Async.PollMin, cfg.Async.PollMax, logger)
			_ = pool.Close()
		}
		if ctx.Err() != nil {
			break
		}
		logger.Warn("AI relay source unavailable", "source", relay.Source, "error", err)
		if !asynccontrol.Pause(ctx, delay) {
			break
		}
		delay = min(delay*2, cfg.Async.PollMax)
	}
	return ctx.Err()
}
