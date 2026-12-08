package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai"
	"github.com/11bronx11/bx_yunpan/backend/internal/ai/grpcclient"
	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aigateway"
	"github.com/11bronx11/bx_yunpan/backend/internal/drive"
	"github.com/11bronx11/bx_yunpan/backend/internal/identity"
	"github.com/11bronx11/bx_yunpan/backend/internal/media"
	"github.com/11bronx11/bx_yunpan/backend/internal/mutation"
	"github.com/11bronx11/bx_yunpan/backend/internal/objectstore"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/breaker"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dbmetrics"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dependencies"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/grpcx"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/registry"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/11bronx11/bx_yunpan/backend/internal/sharing"
	"github.com/11bronx11/bx_yunpan/backend/internal/upload"
)

func RunAPI(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	ctx = outbox.WithSearchEnabled(ctx, cfg.Search.Enabled)
	deps, err := dependencies.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer deps.Close()
	cacheCtx, cacheBackground := newBackgroundGroup(ctx)
	defer cacheBackground.Close()
	metrics := httpapi.NewMetrics(cfg.App.InstanceID)
	dbmetrics.RegisterPool(metrics.Registry, deps.SQL, "core-api")
	sqlRequests := dbmetrics.NewRequestMetrics(metrics.Registry)
	deps.GORM.Logger = dbmetrics.TrackRequests(deps.GORM.Logger)
	driveService := drive.NewService(deps.GORM)
	versions := newReadCache(deps.GORM, deps.RedisCache, cfg)
	versions.Register(metrics.Registry)
	cacheBackground.Go(func() { versions.Run(cacheCtx) })
	reader := readcache.NewHTTP(versions, cfg.Sharing.Secret)
	mutations, err := mutation.New(deps.GORM, cfg.Sharing.Secret, cfg.Sharing.ReceiptPreviousSecrets...)
	if err != nil {
		return err
	}
	mutations.AfterCommit = func(c *gin.Context, b readversions.Bundle) { versions.Sync(c.Request.Context(), b) }
	tokens := identity.NewTokenManager(cfg.Auth)
	identityService := identity.NewService(deps.GORM, tokens, driveService, cfg.Identity.DefaultQuotaBytes)
	identityHTTP := identity.NewHTTP(identityService, tokens, cfg.Auth)
	childrenConcurrency := cfg.Postgres.MaxOpenConns / 2
	if childrenConcurrency < 1 {
		childrenConcurrency = 1
	}
	driveHTTP := drive.NewHTTP(driveService, identityHTTP.Authenticate(), httpapi.LimitConcurrentRequests(childrenConcurrency)).WithReadCache(reader).WithMutations(mutations)
	objects := objectstore.NewService(deps.GORM)
	uploadService := upload.NewService(deps.GORM, deps.Storage, deps.Presigner, deps.Bucket, driveService, objects, identityService, cfg.Upload)
	uploadHTTP := upload.NewHTTP(uploadService, identityHTTP.Authenticate()).WithMutations(mutations)
	mediaService := media.NewService(deps.GORM, objects, deps.Storage, deps.Presigner, deps.Bucket, cfg.Storage.ReadURLTTL)
	fileManager := drive.NewFileManager(driveService, objects, identityService, deps.Presigner, mediaService, cfg.Storage.ReadURLTTL)
	metrics.Registry.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "bx_media_signatures_total", Help: "Demand-driven file/preview signatures issued by this API."}, func() float64 { return float64(fileManager.SignatureCount()) }))
	fileHTTP := drive.NewFileHTTP(fileManager, identityHTTP.Authenticate()).WithReadCache(reader).WithMutations(mutations)
	sharingService := sharing.NewService(deps.GORM, driveService, objects, identityService, cfg.Sharing)
	sharingHTTP := sharing.NewHTTP(sharingService, fileManager, identityHTTP.Authenticate()).WithStorage(deps.Storage).WithReadCache(reader).WithMutations(mutations)
	readiness := httpapi.NewReadiness(true)

	aiHTTP := &aigateway.HTTP{DB: deps.GORM, Enabled: cfg.AI.Enabled, Profile: cfg.AIProfile(), QueryTimeout: cfg.AISplit.QueryTimeout, AskTimeout: cfg.AISplit.AskTimeout, Authenticate: identityHTTP.Authenticate()}
	if cfg.AI.RateLimitEnabled {
		aiHTTP.Limiter = ai.NewRequestLimiter(deps.RedisCoordination, ai.RateLimits{SearchPerMinute: cfg.AI.RateLimitSearchPerMinute, AskPerMinute: cfg.AI.RateLimitAskPerMinute, ReprocessPerMinute: cfg.AI.RateLimitReprocessPerMinute})
	}
	if cfg.AI.Enabled {
		key, err := serviceauth.Private(cfg.AISplit.ScopeSigningSeed)
		if err != nil {
			return err
		}
		aiHTTP.ScopeKey = key
		conn, closeRegistry, err := internalClient(cfg, "ai-query-v2", cfg.AISplit.QueryTarget, cfg.AISplit.QueryToken, grpcx.NewMetrics(metrics.Registry, "client"))
		if err != nil {
			return err
		}
		defer conn.Close()
		defer closeRegistry()
		aiHTTP.Client = pbv2.NewAIQueryServiceClient(conn)
		notifier, cleanup, err := newIndexNotifier(cfg, deps.GORM)
		if err != nil {
			return err
		}
		defer cleanup()
		aiHTTP.Commands = notifier
		uploadHTTP.WithIndexNotifier(indexAfterCommit(notifier, logger, metrics.Registry))
	}
	aiHTTP.ReadCache = versions
	if cfg.AI.Enabled {
		aiCache := newReadCache(nil, deps.RedisCache, cfg)
		aiCache.Control = func(ctx context.Context) (readversions.Domain, time.Time, error) {
			r, e := aiHTTP.Client.GetCacheDomain(ctx, &pbv2.CacheDomainRequest{})
			if e != nil {
				return readversions.Domain{}, time.Time{}, e
			}
			epoch, e := uuid.Parse(r.Epoch)
			if e != nil {
				return readversions.Domain{}, time.Time{}, e
			}
			now, e := time.Parse(time.RFC3339Nano, r.DatabaseTime)
			return readversions.Domain{Name: "ai", Epoch: epoch, ConditionalEnabled: r.ConditionalEnabled, ConfigurationRevision: r.ConfigurationRevision}, now, e
		}
		aiCache.Register(prometheus.WrapRegistererWithPrefix("ai_", metrics.Registry))
		aiHTTP.AICache = aiCache
		cacheBackground.Go(func() { aiCache.Run(cacheCtx) })
	}

	router := httpapi.NewRouter(httpapi.RouterConfig{
		Environment:     cfg.App.Env,
		ServiceName:     "bx-yunpan-api",
		ProbeTimeout:    cfg.HTTP.ProbeTimeout,
		MaxBodyBytes:    cfg.HTTP.MaxBodyBytes,
		V2EventsEnabled: cfg.Outbox.V2EventsEnabled,
		SearchEnabled:   cfg.Search.Enabled,
		Readiness:       readiness,
		Logger:          logger,
		Probes:          deps.Probes(),
		AdvisoryProbes:  deps.AdvisoryProbes(),
		Metrics:         metrics,
		Registrars: []func(*gin.RouterGroup){
			func(v1 *gin.RouterGroup) { v1.Use(sqlRequests.Middleware()) },
			identityHTTP.RegisterRoutes,
			func(v1 *gin.RouterGroup) { mutations.RegisterRoutes(v1, identityHTTP.Authenticate()) },
			driveHTTP.RegisterRoutes,
			fileHTTP.RegisterRoutes,
			uploadHTTP.RegisterRoutes,
			sharingHTTP.RegisterRoutes,
			aiHTTP.RegisterRoutes,
		},
	})
	server := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           router,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("api listening", "address", cfg.HTTP.Addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("api shutdown requested")
		readiness.SetReady(false)
	case err := <-serverErr:
		return fmt.Errorf("serve http: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http: %w", err)
	}
	return nil
}

type splitAIBackend struct {
	query   *grpcclient.Client
	command interface {
		RequestReprocess(context.Context, uuid.UUID, uuid.UUID, string) (ai.Task, error)
	}
	limiter ai.RequestLimiter
}

func (b *splitAIBackend) Search(ctx context.Context, ownerID uuid.UUID, input ai.SearchInput) ([]ai.SearchHit, error) {
	return b.query.Search(ctx, ownerID, input)
}

func (b *splitAIBackend) Ask(ctx context.Context, ownerID uuid.UUID, question string, folderID *uuid.UUID, fileIDs []uuid.UUID) (string, []ai.Citation, error) {
	return b.query.Ask(ctx, ownerID, question, folderID, fileIDs)
}

func (b *splitAIBackend) RequestReprocess(ctx context.Context, ownerID, fileID uuid.UUID, idempotencyKey string) (ai.Task, error) {
	if b.limiter != nil {
		if allowed, err := b.limiter.Allow(ctx, ownerID, "reprocess"); err == nil && !allowed {
			return ai.Task{}, ai.ErrRateLimited
		}
	}
	return b.command.RequestReprocess(ctx, ownerID, fileID, idempotencyKey)
}

// newAIClient 按配置构造 aisvc 客户端。重试策略按接口性质分别定：
// Ask 固定 1 次（不重试），Search 与 Reprocess 可重试。
func newAIClient(cfg config.Config, logger *slog.Logger, registerer prometheus.Registerer) (*grpcclient.Client, func(), error) {
	closeRegistry := func() {}
	target := cfg.AIService.Target
	var options []grpc.DialOption
	if cfg.Registry.Enabled {
		etcdClient, err := registry.Open(cfg.Registry)
		if err != nil {
			return nil, closeRegistry, err
		}
		options = append(options, grpc.WithResolvers(registry.NewBuilder(etcdClient, logger, registry.NewMetrics(registerer))))
		target = registry.Scheme + "://" + cfg.Registry.Prefix
		closeRegistry = func() { _ = etcdClient.Close() }
	}

	retry := func(attempts int) grpcclient.RetryPolicy {
		return grpcclient.RetryPolicy{
			MaxAttempts: attempts,
			BaseBackoff: cfg.AIService.RetryBaseBackoff,
			MaxBackoff:  cfg.AIService.RetryMaxBackoff,
		}
	}
	client, err := grpcclient.New(grpcclient.Config{
		DialOptions: options,
		Target:      target,
		CallTimeout: cfg.AIService.CallTimeout,
		SearchRetry: retry(cfg.AIService.SearchMaxAttempts),
		// LLM 调用非幂等且有成本，超时重试可能重复计费还返回两份不同答案。
		AskRetry:       retry(1),
		ReprocessRetry: retry(cfg.AIService.ReprocessMaxAttempts),
		Breaker: breaker.Config{
			Window:         cfg.AIService.BreakerWindow,
			MinRequests:    cfg.AIService.BreakerMinRequests,
			FailureRate:    cfg.AIService.BreakerFailureRate,
			OpenTimeout:    cfg.AIService.BreakerOpenTimeout,
			HalfOpenProbes: cfg.AIService.BreakerHalfOpenProbes,
		},
	})
	if err != nil {
		closeRegistry()
		return nil, func() {}, err
	}
	return client, closeRegistry, nil
}
