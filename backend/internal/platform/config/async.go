package config

import (
	"errors"
	"strings"
	"time"
)

type Async struct {
	CoreOutboxDSN, AIOutboxDSN                                       string
	BrokerPrefix                                                     string
	MaxAttempts, MaxDispatches, StagingDays                          int
	TaskLifetime                                                     time.Duration
	ControlDSN, BusinessReadDSN                                      string
	ControlMaxOpen, ControlMaxIdle, CriticalMaxOpen                  int
	RelayRows, RelayBytes                                            int
	PollMin, PollMax, Lease                                          time.Duration
	Concurrency                                                      int
	ScanInterval                                                     time.Duration
	ScanBatch                                                        int
	RecoveryInterval                                                 time.Duration
	RecoveryBatch                                                    int
	RetryBase, RetryCap, CommitWindow, OutputSafety, DetailRetention time.Duration
}

func loadAsync() Async {
	return Async{
		CoreOutboxDSN: env("CORE_OUTBOX_DSN", ""), AIOutboxDSN: env("AI_OUTBOX_DSN", ""),
		BrokerPrefix: env("ASYNC_BROKER_PREFIX", "bx.async.v3"),
		MaxAttempts:  envInt("ASYNC_MAX_ATTEMPTS", 12), MaxDispatches: envInt("ASYNC_MAX_DISPATCHES", 20), StagingDays: envInt("ASYNC_STAGING_DAYS", 14), TaskLifetime: envDuration("ASYNC_TASK_LIFETIME", 24*time.Hour),
		ControlDSN: env("ASYNC_CONTROL_DSN", ""), BusinessReadDSN: env("POSTGRES_READONLY_DSN", ""),
		ControlMaxOpen: envInt("ASYNC_CONTROL_MAX_OPEN_CONNS", 8), ControlMaxIdle: envInt("ASYNC_CONTROL_MAX_IDLE_CONNS", 2), CriticalMaxOpen: envInt("ASYNC_CONTROL_CRITICAL_CONNS", 2),
		RelayRows: envInt("ASYNC_RELAY_ROWS", 200), RelayBytes: envInt("ASYNC_RELAY_BYTES", 1<<20), PollMin: envDuration("ASYNC_POLL_MIN", 100*time.Millisecond), PollMax: envDuration("ASYNC_POLL_MAX", 2*time.Second), Lease: envDuration("ASYNC_LEASE", 30*time.Second),
		Concurrency:      envInt("ASYNC_WORKER_CONCURRENCY", 2),
		RecoveryInterval: envDuration("ASYNC_RECOVERY_INTERVAL", time.Second), RecoveryBatch: envInt("ASYNC_RECOVERY_BATCH", 100),
		ScanInterval: envDuration("ASYNC_GC_SCAN_INTERVAL", 5*time.Minute), ScanBatch: envInt("ASYNC_GC_SCAN_BATCH", 100), RetryBase: envDuration("ASYNC_RETRY_BASE", 5*time.Second), RetryCap: envDuration("ASYNC_RETRY_CAP", 5*time.Minute), CommitWindow: envDuration("ASYNC_COMMIT_WINDOW", 24*time.Hour), OutputSafety: envDuration("ASYNC_OUTPUT_SAFETY", time.Hour), DetailRetention: envDuration("ASYNC_DETAIL_RETENTION", 7*24*time.Hour),
	}
}

func (c Config) validateAsync() error {
	a := c.Async
	if c.Role == "core-rpc-worker" {
		if c.AISplit.CommandToken == "" || c.AISplit.CommandTarget == "" {
			return errors.New("AI command service identity and target required")
		}
		if c.AISplit.ProcessingSigningSeed == "" {
			return errors.New("AI_PROCESSING_SIGNING_SEED is required for core-rpc-worker")
		}
	}
	if c.Role == "core-outbox-relay" || c.Role == "outbox-relay" {
		if a.CoreOutboxDSN == "" {
			return errors.New("CORE_OUTBOX_DSN is required for the Core relay")
		}
	}
	if c.Role == "ai-outbox-relay" && a.AIOutboxDSN == "" {
		return errors.New("AI_OUTBOX_DSN is required for the AI relay")
	}
	if c.Role == "ai-cache-worker" && (c.Redis.CacheAddr == "" || c.AISplit.CommitDSN == "") {
		return errors.New("AI cache worker requires Redis and AI_COMMIT_DSN")
	}
	if c.Role == "cache-worker" && (c.Redis.CacheAddr == "" || c.ReadCache.CoreReceiptDSN == "") {
		return errors.New("cache-worker requires cache Redis and receipt writer DSN")
	}
	if strings.TrimSpace(c.App.InstanceID) == "" || c.Postgres.MaxOpenConns < 1 || c.Postgres.MaxIdleConns < 0 || c.Postgres.MaxIdleConns > c.Postgres.MaxOpenConns {
		return errors.New("invalid async instance or business pool bounds")
	}
	if c.Role == "upload-worker" || c.Role == "object-worker" || c.Role == "media-worker" || c.Role == "gc-worker" || c.Role == "maintenance-worker" || c.Role == "async-import" {
		if c.Storage.Endpoint == "" || c.Storage.Bucket == "" || c.Storage.AccessKey == "" || c.Storage.SecretKey == "" {
			return errors.New("storage endpoint, bucket and credentials are required for storage roles")
		}
	}
	if strings.TrimSpace(a.ControlDSN) == "" || asyncBusinessReader(c.Role) && strings.TrimSpace(a.BusinessReadDSN) == "" {
		return errors.New("ASYNC_CONTROL_DSN and POSTGRES_READONLY_DSN are required for async roles")
	}
	if a.ControlDSN == a.BusinessReadDSN || a.ControlDSN == c.Postgres.PrimaryDSN {
		return errors.New("control database must be independent of business database")
	}
	if c.Role != "core-outbox-relay" && c.Role != "ai-outbox-relay" && c.Role != "outbox-relay" && c.TaskQueue.URL == "" {
		return errors.New("RABBITMQ_URL is required for async roles")
	}
	if a.MaxAttempts < 1 || a.MaxDispatches < 1 || a.StagingDays < 1 || a.TaskLifetime <= 0 || time.Duration(a.StagingDays)*24*time.Hour <= c.Upload.SessionTTL+a.TaskLifetime+a.CommitWindow+a.OutputSafety {
		return errors.New("invalid async retry/lifecycle budgets")
	}
	if err := a.validateRuntime(); err != nil {
		return err
	}

	if (c.Role == "upload-worker" || c.Role == "object-worker" || c.Role == "media-worker" || c.Role == "gc-worker" || c.Role == "core-rpc-worker") && c.Postgres.PrimaryDSN == "" {
		return errors.New("domain worker requires business write DSN")
	}
	return nil
}

func asyncBusinessReader(role string) bool {
	switch role {
	case "async-control", "worker", "outbox-relay", "core-outbox-relay", "ai-outbox-relay", "cache-worker", "ai-cache-worker":
		return false
	}
	return true
}

func (a Async) validateRuntime() error {
	if a.TaskLifetime <= 0 || a.TaskLifetime+a.OutputSafety+time.Hour >= 8*24*time.Hour {
		return errors.New("async task lifetime and I/O safety must fit the eight-day AI retirement grace")
	}
	if a.BrokerPrefix == "" || a.BrokerPrefix == "bx.async.v1" || a.BrokerPrefix == "bx.async.v2" {
		return errors.New("ASYNC_BROKER_PREFIX must identify a v3 queue namespace")
	}

	if a.ControlMaxOpen < 1 || a.ControlMaxIdle < 0 || a.ControlMaxIdle > a.ControlMaxOpen || a.CriticalMaxOpen < 1 || a.RelayRows < 1 || a.RelayRows > 2000 || a.RelayBytes < 1024 || a.RelayBytes > 16<<20 || a.Concurrency < 1 || a.Concurrency > 128 || a.ScanBatch < 1 || a.RecoveryBatch < 1 || a.RecoveryBatch > 2000 {
		return errors.New("invalid async bounds")
	}
	if a.PollMin <= 0 || a.PollMax < a.PollMin || a.Lease < 3*time.Second || a.RetryBase <= 0 || a.RetryCap < a.RetryBase || a.CommitWindow <= 0 || a.OutputSafety < 10*time.Minute || a.ScanInterval <= 0 || a.RecoveryInterval <= 0 || a.DetailRetention <= a.CommitWindow {
		return errors.New("invalid async time budgets")
	}
	if a.MaxAttempts < 1 || a.MaxDispatches < 1 {
		return errors.New("invalid async attempt budgets")
	}
	return nil
}
