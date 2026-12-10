package cachejobs

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/11bronx11/bx_yunpan/backend/internal/aisystem"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"os"
	"testing"
	"time"
)

func TestProjectionCrashWindowsAndReadOnlyFinalReconcile(t *testing.T) {
	if os.Getenv("TEST_REDIS_ADDR") == "" {
		t.Skip("real Redis required")
	}
	db := testdb.Business(t)
	control := testdb.Control(t)
	pool, _ := control.DB()
	pool.SetMaxOpenConns(1)
	store := asynccontrol.New(control)
	store.ProtocolVersion = 3
	owner, folder := uuid.New(), uuid.New()
	if err := readversions.EnsureFolder(db, owner, folder); err != nil {
		t.Fatal(err)
	}
	if err := readversions.Transaction(db, func(tx *gorm.DB) error {
		return readversions.Mark(tx, "readable", readversions.Directory(owner, folder))
	}); err != nil {
		t.Fatal(err)
	}
	relay := asynccontrol.Relay{Control: store, Business: db, Source: "business-primary", PlanDomain: asynccontrol.EffectCore, Rows: 100, Bytes: 1 << 20}
	ctx := context.Background()
	token, ok, err := store.AcquireModule(ctx, "relay", "cache-test")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := relay.Step(ctx, token); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	reserved, ok, err := store.Reserve(context.Background(), asynccontrol.CoreCacheQueue)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	task, ok, err := store.Claim(context.Background(), reserved.Notice())
	if err != nil || !ok || task.ChainID == nil {
		t.Fatal(ok, err)
	}
	testProjectionReceipt(t, ctx, db, store, task, nil)
}

func testProjectionReceipt(t *testing.T, ctx context.Context, db *gorm.DB, store *asynccontrol.Store, task asynccontrol.Task, observe func(*gorm.DB, readprotocol.Scope, time.Duration) (readprotocol.Evidence, error)) {
	t.Helper()
	var bundle readprotocol.Bundle
	if err := json.Unmarshal(task.Input, &bundle); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR")})
	defer client.Close()
	cache := readcache.New(db, client, readcache.Defaults())
	cache.DomainName = bundle.Source
	if err := cache.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	worker := &Worker{Sources: map[string]Source{bundle.Source: {Read: db, Write: db, Cache: cache, Observe: observe}}}
	boom := errors.New("injected crash")
	worker.AfterLua = func() error { return boom }
	if _, _, err := worker.Execute(ctx, task); !errors.Is(err, boom) {
		t.Fatal("Q02", err)
	}
	if _, found, err := worker.Lookup(ctx, task); err != nil || found {
		t.Fatal("Q02 premature receipt", found, err)
	}
	if r, hit := cache.Get(ctx, bundle.Epoch, bundle.Scopes[0].Scope); !hit || r.Revision != bundle.Scopes[0].Revision {
		t.Fatal("Q02 Lua not applied", r, hit)
	}
	worker.AfterLua = nil
	worker.AfterReceipt = func() error { return boom }
	if _, _, err := worker.Execute(ctx, task); !errors.Is(err, boom) {
		t.Fatal("Q03", err)
	}
	completion, found, err := worker.Lookup(ctx, task)
	if err != nil || !found {
		t.Fatal("Q03 durable receipt missing", found, err)
	}
	if err := store.Complete(ctx, task, completion); err != nil {
		t.Fatal(err)
	}
	var current asynccontrol.Task
	store.DB.First(&current, "id=?", task.ID)
	if current.State != asynccontrol.Done {
		t.Fatal("Q03", current.State)
	}
	table := "async_commit_receipts"
	if bundle.Source == "ai" {
		table = "ai_commit_receipts"
	}
	var receipts int64
	if err := db.Table(table).Where("task_id=? AND effect_kind=?", task.ID, task.Kind).Count(&receipts).Error; err != nil || receipts != 1 {
		t.Fatal("missing common receipt", receipts, err)
	}
	client.Close() // A durable receipt can still prove completion without Redis.
	if _, found, err := worker.Lookup(ctx, task); err != nil || !found {
		t.Fatal("Q03 repeated Redis", found, err)
	}
	missing := task
	missing.ID = uuid.New()
	missing.SemanticKey = "missing"
	missing.Phase = "reconcile"
	if _, found, err := worker.Lookup(ctx, missing); err != nil || found {
		t.Fatal(err, found)
	}
	if _, _, err := worker.Execute(ctx, missing); !errors.Is(err, asynccontrol.ErrReceiptMissing) {
		t.Fatal("Q04 executed during final reconciliation", err)
	}
}
func TestAIProjectionSourceWaitsForSafeXminAndDeduplicatesTransaction(t *testing.T) {
	db := testdb.AI(t)
	ctx := context.Background()
	slow := db.Begin()
	defer slow.Rollback()
	insert := func(tx *gorm.DB, id uuid.UUID) {
		t.Helper()
		if err := tx.Exec(`INSERT INTO ai_objects(object_id,content_generation,content_hash,size,media_type,profile_id,profile_revision) VALUES(?,1,'hash',1,'text/plain','profile','1')`, id).Error; err != nil {
			t.Fatal(err)
		}
	}
	first, second := uuid.New(), uuid.New()
	insert(slow, first)
	insert(db, second)
	relay := &asynccontrol.Relay{Business: db, Source: "ai-task-primary", SourceTable: "ai_task_outbox", PlanDomain: asynccontrol.EffectAI, Rows: 100, Bytes: 1 << 20}
	events, err := relay.Read(ctx, asynccontrol.Position{LastXID: "0"})
	if err != nil || len(events) != 0 {
		t.Fatal("AI source crossed open transaction", len(events), err)
	}
	if err := slow.Exec("UPDATE ai_objects SET profile_revision='2' WHERE object_id=?", first).Error; err != nil {
		t.Fatal(err)
	}
	if err := slow.Commit().Error; err != nil {
		t.Fatal(err)
	}
	events, err = relay.Read(ctx, asynccontrol.Position{LastXID: "0"})
	if err != nil || len(events) != 2 {
		t.Fatal("AI event was skipped", len(events), err)
	}
	var plan asynccontrol.TaskPlan
	if err := json.Unmarshal(events[0].TaskPlan, &plan); err != nil || len(plan.Nodes) != 1 {
		t.Fatal(plan, err)
	}
	var bundle readprotocol.Bundle
	if err := json.Unmarshal(plan.Nodes[0].Input, &bundle); err != nil || bundle.Scopes[0].Revision != "1" {
		t.Fatal("AI transaction duplicated revision", bundle, err)
	}
	control := testdb.Control(t)
	pool, _ := control.DB()
	pool.SetMaxOpenConns(1)
	store := asynccontrol.New(control)
	store.ProtocolVersion = 3
	relay.Control = store
	relay.ModuleName = "relay:ai-task-primary"
	token, ok, err := store.AcquireModule(ctx, relay.ModuleName, "test-ai-source")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if count, err := relay.Step(ctx, token); err != nil || count != 2 {
		t.Fatal("AI source checkpoint fencing", count, err)
	}
	if err := store.RenewModule(ctx, relay.ModuleName, token); err != nil {
		t.Fatal(err)
	}
	if count, err := relay.Step(ctx, token); err != nil || count != 0 {
		t.Fatal("AI source duplicate intake", count, err)
	}
	insert(db, uuid.New())
	if err := db.Exec("UPDATE ai_task_outbox SET created_at=clock_timestamp()-interval '1 day'").Error; err != nil {
		t.Fatal(err)
	}
	if err := aisystem.MaintainTaskPlans(ctx, db, store, 100, time.Second); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	db.Table("ai_task_outbox").Count(&remaining)
	if remaining != 1 {
		t.Fatal("AI outbox maintenance crossed its own accepted position", remaining)
	}
	if os.Getenv("TEST_REDIS_ADDR") != "" {
		reserved, ok, err := store.Reserve(ctx, asynccontrol.AICacheQueue)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		task, ok, err := store.Claim(ctx, reserved.Notice())
		if err != nil || !ok || task.ChainID == nil {
			t.Fatal(ok, err)
		}
		testProjectionReceipt(t, ctx, db, store, task, ObserveAI)
	}
}
