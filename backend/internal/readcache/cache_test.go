package readcache

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func realCache(t *testing.T) *Cache {
	t.Helper()
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_REDIS_ADDR not set; real Lua unverified")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: 0})
	t.Cleanup(func() { client.Close() })
	c := New(nil, client, Defaults())
	c.prefix = "test:read:" + uuid.NewString() + ":"
	c.state.Store(&controlState{domain: readversions.Domain{Epoch: uuid.New(), ConditionalEnabled: true}, deadline: time.Now().Add(time.Minute)})
	return c
}
func evidence(s readprotocol.Scope, revision string) readprotocol.Evidence {
	now := time.Now().UTC()
	return readprotocol.Evidence{Scope: s, Revision: revision, State: "readable", ObservedAt: now, ValidUntil: now.Add(time.Minute)}
}
func TestRedisFillNonceLossAndMonotoneBigint(t *testing.T) {
	c := realCache(t)
	ctx := context.Background()
	d, _ := c.Current()
	s := readversions.Directory(uuid.New(), uuid.New())
	key := c.key(d.Epoch, s)
	t.Cleanup(func() { c.Redis.Del(ctx, key) })
	nonce, err := c.BeginFill(ctx, d.Epoch, s)
	if err != nil || nonce == "" {
		t.Fatal(nonce, err)
	}
	old := evidence(s, "9007199254740992")
	newer := evidence(s, "9007199254740993")
	if result, err := c.publish(ctx, "advance", d.Epoch, newer, ""); err != nil || result != "advanced" {
		t.Fatal(result, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, old, nonce); err != nil || result != "fill_rejected" {
		t.Fatal("R01", result, err)
	}
	if err := c.Redis.Del(ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, old, nonce); err != nil || result != "fill_rejected" {
		t.Fatal("R02", result, err)
	}
	next, err := c.BeginFill(ctx, d.Epoch, s)
	if err != nil || next == nonce || next == "" {
		t.Fatal(next, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, old, nonce); err != nil || result != "fill_rejected" {
		t.Fatal("R03", result, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, newer, next); err != nil || result != "advanced" {
		t.Fatal(result, err)
	}
	before, _ := c.Redis.Get(ctx, key).Result()
	for _, revision := range []string{newer.Revision, old.Revision, newer.Revision} {
		e := evidence(s, revision)
		if _, err := c.publish(ctx, "advance", d.Epoch, e, ""); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := c.Redis.Get(ctx, key).Result()
	if before != after {
		t.Fatal("R04 duplicate/older messages renewed or changed evidence")
	}
	maximum := evidence(s, "9223372036854775807")
	if result, err := c.publish(ctx, "advance", d.Epoch, maximum, ""); err != nil || result != "advanced" {
		t.Fatal("R06", result, err)
	}
	record, ok := c.Get(ctx, d.Epoch, s)
	if !ok || record.Revision != maximum.Revision {
		t.Fatal(record, ok)
	}
}
func TestRedisExpiredEvidenceCorruptionAndEpoch(t *testing.T) {
	c := realCache(t)
	ctx := context.Background()
	d, _ := c.Current()
	s := readversions.Directory(uuid.New(), uuid.New())
	key := c.key(d.Epoch, s)
	t.Cleanup(func() { c.Redis.Del(ctx, key) })
	e := evidence(s, "10")
	e.ObservedAt = e.ObservedAt.Add(-2 * time.Minute)
	e.ValidUntil = e.ValidUntil.Add(-2 * time.Minute)
	if result, err := c.publish(ctx, "advance", d.Epoch, e, ""); err != nil || result != "expired_evidence" {
		t.Fatal("R05", result, err)
	}
	if c.Redis.Exists(ctx, key).Val() != 0 {
		t.Fatal("expired message recreated key")
	}
	r := Record{Evidence: e, Epoch: d.Epoch, ObservedMS: e.ObservedAt.UnixMilli(), UntilMS: e.ValidUntil.UnixMilli()}
	raw, _ := json.Marshal(r)
	c.Redis.Set(ctx, key, raw, time.Minute)
	if _, ok := c.Get(ctx, d.Epoch, s); ok {
		t.Fatal("R08 stale restored record trusted despite physical TTL")
	}
	c.Redis.Set(ctx, key, "corrupt", time.Minute)
	nonce, err := c.BeginFill(ctx, d.Epoch, s)
	if err != nil || nonce == "" {
		t.Fatal(nonce, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, evidence(s, "1"), nonce); err != nil || result != "advanced" {
		t.Fatal(result, err)
	}
	next := uuid.New()
	if _, ok := c.Get(ctx, next, s); ok {
		t.Fatal("R10 old epoch leaked")
	}
	c.state.Store(&controlState{domain: d, deadline: time.Now().Add(-time.Second)})
	if _, valid := c.Current(); valid {
		t.Fatal("R09 control lease renewed by read")
	}
}
func TestEntityTagWeakComparison(t *testing.T) {
	for _, tt := range []struct {
		header string
		match  bool
	}{
		{`"a", W/"target", "b"`, true}, {`"target"`, true}, {`W/"target"`, true}, {`*`, true}, {`"comma,in,tag", "target"`, true},
		{`"target",`, false}, {`"target" garbage`, false}, {`W/target`, false}, {`"wrong"`, false}, {``, false},
	} {
		if got := Match(tt.header, `W/"target"`); got != tt.match {
			t.Errorf("%q: %v", tt.header, got)
		}
	}
}

func TestTombstoneSurvivesForcedObservationAndExpiredFillerCannotPublish(t *testing.T) {
	c := realCache(t)
	ctx := context.Background()
	d, _ := c.Current()
	scope := readversions.Directory(uuid.New(), uuid.New())
	key := c.key(d.Epoch, scope)
	t.Cleanup(func() { c.Redis.Del(ctx, key) })
	deleted := evidence(scope, "11")
	deleted.State = "deleted"
	if result, err := c.publish(ctx, "advance", d.Epoch, deleted, ""); err != nil || result != "advanced" {
		t.Fatal(result, err)
	}
	nonce, err := c.BeginObservation(ctx, d.Epoch, scope)
	if err != nil || nonce == "" {
		t.Fatal(nonce, err)
	}
	if result, err := c.publish(ctx, "advance", d.Epoch, evidence(scope, "12"), ""); err != nil || result != "newer_present" {
		t.Fatal("D07 tombstone resurrected while filling", result, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, evidence(scope, "12"), nonce); err != nil || result != "fill_rejected" {
		t.Fatal("D07 old observer resurrected tombstone", result, err)
	}
	raw := c.Redis.Get(ctx, key).Val()
	var fill map[string]any
	if err := json.Unmarshal([]byte(raw), &fill); err != nil {
		t.Fatal(err)
	}
	fill["fill_until_ms"] = time.Now().Add(-time.Second).UnixMilli()
	encoded, _ := json.Marshal(fill)
	c.Redis.Set(ctx, key, encoded, time.Minute)
	next, err := c.BeginFill(ctx, d.Epoch, scope)
	if err != nil || next == "" || next == nonce {
		t.Fatal("R03 expired filling lease was not replaced", next, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, deleted, nonce); err != nil || result != "fill_rejected" {
		t.Fatal("R03 expired filler published", result, err)
	}
	if result, err := c.FinishFill(ctx, d.Epoch, deleted, next); err != nil || result != "advanced" {
		t.Fatal(result, err)
	}
}
