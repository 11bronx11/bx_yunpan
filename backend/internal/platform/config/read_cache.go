package config

import (
	"errors"
	"time"
)

type ReadCache struct {
	CoreReceiptDSN, AISourceDSN, AIReceiptDSN                     string
	Enabled                                                       bool
	ProtocolVersion                                               int
	ProofTTL, FillTimeout, RedisBudget, ControlLease, ClockMargin time.Duration
	FallbackConcurrency                                           int
}

func loadReadCache() ReadCache {
	return ReadCache{
		CoreReceiptDSN: env("CACHE_RECEIPT_DSN", ""), AISourceDSN: env("AI_CACHE_SOURCE_DSN", ""), AIReceiptDSN: env("AI_CACHE_RECEIPT_DSN", ""),
		Enabled: envBool("CLIENT_CACHE_ENABLED", false), ProtocolVersion: envInt("READ_CACHE_PROTOCOL_VERSION", 1),
		ProofTTL: envDuration("READ_CACHE_PROOF_TTL", time.Minute), FillTimeout: envDuration("READ_CACHE_FILL_TIMEOUT", 3*time.Second),
		RedisBudget: envDuration("READ_CACHE_REDIS_BUDGET", 50*time.Millisecond), ControlLease: envDuration("READ_CACHE_CONTROL_LEASE", 20*time.Second),
		ClockMargin: envDuration("READ_CACHE_CLOCK_MARGIN", 2*time.Second), FallbackConcurrency: envInt("READ_CACHE_FALLBACK_CONCURRENCY", 4),
	}
}
func (c ReadCache) validate() error {
	// Zero supports hand-built legacy configs in internal callers. Loaded
	// configs always have an explicit protocol and must satisfy these bounds.
	if c.ProtocolVersion == 0 && !c.Enabled {
		return nil
	}
	if c.ProtocolVersion != 1 || c.ProofTTL <= c.ClockMargin || c.ProofTTL > time.Minute || c.ClockMargin <= 0 || c.FillTimeout <= 0 || c.RedisBudget <= 0 || c.ControlLease < time.Second || c.FallbackConcurrency < 1 || c.FallbackConcurrency > 128 {
		return errors.New("invalid read cache protocol or budgets")
	}
	return nil
}
