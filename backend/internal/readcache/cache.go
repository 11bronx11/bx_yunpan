package readcache

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/platform/breaker"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

//go:embed scripts.lua
var scriptSource string
var script = redis.NewScript(scriptSource)
var ErrUnavailable = errors.New("read cache fallback capacity unavailable")

type Options struct {
	Enabled                                                       bool
	ProofTTL, FillTimeout, RedisBudget, ControlLease, ClockMargin time.Duration
	FallbackConcurrency                                           int
}

func Defaults() Options {
	return Options{Enabled: false, ProofTTL: time.Minute, FillTimeout: 3 * time.Second, RedisBudget: 50 * time.Millisecond, ControlLease: 20 * time.Second, ClockMargin: 2 * time.Second, FallbackConcurrency: 4}
}

type Record struct {
	readprotocol.Evidence
	Epoch      uuid.UUID `json:"epoch"`
	Nonce      string    `json:"nonce"`
	ObservedMS int64     `json:"observed_at_ms"`
	UntilMS    int64     `json:"valid_until_ms"`
}
type controlState struct {
	domain   readversions.Domain
	deadline time.Time
}
type Cache struct {
	snapshots  singleflight.Group
	metrics    *Metrics
	DomainName string
	Control    func(context.Context) (readversions.Domain, time.Time, error)
	Redis      redis.UniversalClient
	DB         *gorm.DB
	Options    Options
	state      atomic.Pointer[controlState]
	breaker    *breaker.Breaker
	fallback   chan struct{}
	prefix     string
}

func New(db *gorm.DB, r redis.UniversalClient, o Options) *Cache {
	d := Defaults()
	if o.ProofTTL <= 0 {
		o.ProofTTL = d.ProofTTL
	}
	if o.FillTimeout <= 0 {
		o.FillTimeout = d.FillTimeout
	}
	if o.RedisBudget <= 0 {
		o.RedisBudget = d.RedisBudget
	}
	if o.ControlLease <= 0 {
		o.ControlLease = d.ControlLease
	}
	if o.ClockMargin <= 0 {
		o.ClockMargin = d.ClockMargin
	}
	if o.FallbackConcurrency < 1 {
		o.FallbackConcurrency = d.FallbackConcurrency
	}
	return &Cache{DB: db, Redis: r, Options: o, breaker: breaker.New(breaker.Config{MinRequests: 3, OpenTimeout: time.Second}), fallback: make(chan struct{}, o.FallbackConcurrency), prefix: "bx:read:v1:"}
}
func (c *Cache) Current() (readversions.Domain, bool) {
	s := c.state.Load()
	if s == nil {
		return readversions.Domain{}, false
	}
	return s.domain, time.Now().Before(s.deadline)
}

// Renew runs only on the background control plane, never on a normal 304.
func (c *Cache) Renew(ctx context.Context) error {
	started := time.Now()
	var row struct {
		readversions.Domain
		DBTime time.Time
	}
	var err error
	if c.Control != nil {
		row.Domain, row.DBTime, err = c.Control(ctx)
	} else {
		name := c.DomainName
		if name == "" {
			name = "core"
		}
		err = c.DB.WithContext(ctx).Raw("SELECT *,clock_timestamp() AS db_time FROM cache_domains WHERE name=?", name).Scan(&row).Error
	}
	if err != nil {
		return err
	}
	if row.Epoch == uuid.Nil {
		return errors.New("cache domain not initialized")
	}
	if row.DBTime.Before(started.Add(-c.Options.ClockMargin)) || row.DBTime.After(time.Now().Add(c.Options.ClockMargin)) {
		return errors.New("read cache clock skew exceeds margin")
	}
	c.state.Store(&controlState{domain: row.Domain, deadline: started.Add(c.Options.ControlLease)})
	return nil
}
func (c *Cache) Run(ctx context.Context) {
	renew := func() {
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = c.Renew(bounded)
	}
	renew()
	t := time.NewTicker(c.Options.ControlLease / 4)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			renew()
		}
	}
}
func (c *Cache) key(epoch uuid.UUID, s readprotocol.Scope) string {
	return c.prefix + epoch.String() + ":" + s.Type + ":{" + s.OwnerID.String() + ":" + s.ResourceID.String() + "}"
}
func (c *Cache) budget(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.Options.RedisBudget)
}
func (c *Cache) eval(ctx context.Context, epoch uuid.UUID, s readprotocol.Scope, args ...any) (string, error) {
	if c.Redis == nil {
		return "", ErrUnavailable
	}
	done, err := c.breaker.Allow()
	if err != nil {
		return "", err
	}
	result, err := script.Run(ctx, c.Redis, []string{c.key(epoch, s)}, args...).Text()
	done(err == nil)
	if c.metrics != nil {
		op, _ := args[0].(string)
		outcome := result
		if err != nil {
			outcome = "unavailable"
		}
		c.metrics.scripts.WithLabelValues(op, outcome).Inc()
	}
	return result, err
}
func (c *Cache) Get(ctx context.Context, epoch uuid.UUID, s readprotocol.Scope) (Record, bool) {
	if c.Redis == nil {
		c.record(s.Type, "unavailable")
		return Record{}, false
	}
	done, err := c.breaker.Allow()
	if err != nil {
		c.record(s.Type, "circuit_open")
		return Record{}, false
	}
	data, err := c.Redis.Get(ctx, c.key(epoch, s)).Bytes()
	done(err == nil || errors.Is(err, redis.Nil))
	if err != nil {
		if errors.Is(err, redis.Nil) {
			c.record(s.Type, "missing")
		} else {
			c.record(s.Type, "unavailable")
		}
		return Record{}, false
	}
	var r Record
	if json.Unmarshal(data, &r) != nil || r.Scope != s || r.Epoch != epoch || r.ValidUntil.UnixMilli() != r.UntilMS || r.ObservedAt.UnixMilli() != r.ObservedMS || (s.Type == "shares" && r.TemporalRevision == "") || !readprotocol.Revision(r.Revision) || (r.State != "readable" && r.State != "deleted") || r.ObservedMS > time.Now().Add(c.Options.ClockMargin).UnixMilli() || r.UntilMS > r.ObservedMS+c.Options.ProofTTL.Milliseconds() {
		c.record(s.Type, "untrusted")
		return Record{}, false
	}
	if r.UntilMS <= time.Now().Add(c.Options.ClockMargin).UnixMilli() {
		c.record(s.Type, "expired")
		return Record{}, false
	}
	c.record(s.Type, "trusted")
	return r, true
}
func (c *Cache) BeginObservation(ctx context.Context, epoch uuid.UUID, s readprotocol.Scope) (string, error) {
	nonce := uuid.NewString()
	result, err := c.eval(ctx, epoch, s, "begin", epoch.String(), time.Now().UnixMilli(), nonce, c.Options.FillTimeout.Milliseconds(), "force")
	if err != nil || result != "begun" {
		return "", err
	}
	return nonce, nil
}
func (c *Cache) BeginFill(ctx context.Context, epoch uuid.UUID, s readprotocol.Scope) (string, error) {
	nonce := uuid.NewString()
	result, err := c.eval(ctx, epoch, s, "begin", epoch.String(), time.Now().UnixMilli(), nonce, c.Options.FillTimeout.Milliseconds())
	if err != nil || result != "begun" {
		return "", err
	}
	return nonce, nil
}
func (c *Cache) publish(ctx context.Context, mode string, epoch uuid.UUID, e readprotocol.Evidence, nonce string) (string, error) {
	if !e.Scope.Valid() || !readprotocol.Revision(e.Revision) {
		return "", errors.New("invalid read cache evidence")
	}
	if maxUntil := e.ObservedAt.Add(c.Options.ProofTTL); e.ValidUntil.After(maxUntil) {
		e.ValidUntil = maxUntil
	}
	r := Record{Evidence: e, Epoch: epoch, Nonce: uuid.NewString(), ObservedMS: e.ObservedAt.UnixMilli(), UntilMS: e.ValidUntil.UnixMilli()}
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return c.eval(ctx, epoch, e.Scope, mode, epoch.String(), time.Now().UnixMilli(), string(raw), nonce, c.Options.ClockMargin.Milliseconds())
}
func (c *Cache) FinishFill(ctx context.Context, epoch uuid.UUID, e readprotocol.Evidence, nonce string) (string, error) {
	return c.publish(ctx, "finish", epoch, e, nonce)
}
func (c *Cache) AdvanceCommitted(ctx context.Context, b readprotocol.Bundle) error {
	if err := b.Validate(); err != nil {
		return err
	}
	d, valid := c.Current()
	if !valid || d.Epoch != b.Epoch {
		return errors.New("wrong_epoch")
	}
	for _, e := range b.Scopes {
		result, err := c.publish(ctx, "advance", b.Epoch, e, "")
		if err != nil {
			return err
		}
		switch result {
		case "advanced", "unchanged", "newer_present":
		default:
			return fmt.Errorf("cache projection: %s", result)
		}
	}
	return nil
}
func (c *Cache) Sync(ctx context.Context, b readprotocol.Bundle) {
	bounded, cancel := c.budget(ctx)
	defer cancel()
	_ = c.AdvanceCommitted(bounded, b)
}
func (c *Cache) Acquire(ctx context.Context) (func(), error) {
	started := time.Now()
	defer func() {
		if c.metrics != nil {
			c.metrics.queue.Observe(time.Since(started).Seconds())
		}
	}()
	release := func() func() {
		if c.metrics != nil {
			c.metrics.fallback.Inc()
		}
		return func() {
			<-c.fallback
			if c.metrics != nil {
				c.metrics.fallback.Dec()
			}
		}
	}
	select {
	case c.fallback <- struct{}{}:
		return release(), nil
	default:
	}
	t := time.NewTimer(40 * time.Millisecond)
	defer t.Stop()
	select {
	case c.fallback <- struct{}{}:
		return release(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
		return nil, ErrUnavailable
	}
}
func (c *Cache) ProofTTL() time.Duration { return c.Options.ProofTTL }
func MillisHeader(t time.Time) string    { return strconv.FormatInt(t.UnixMilli(), 10) }
