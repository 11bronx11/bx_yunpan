package cachejobs

import (
	"context"
	"encoding/json"
	"errors"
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
	if err := control.Exec("SET bx.coordination_protocol='v3'; UPDATE control_settings SET value='v3' WHERE key='coordination_protocol'").Error; err != nil {
		t.Fatal(err)
	}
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
	var event struct{ Payload json.RawMessage }
	db.Table("outbox_events").Take(&event)
	var bundle readprotocol.Bundle
	if err := json.Unmarshal(event.Payload, &bundle); err != nil {
		t.Fatal(err)
	}
	// Q01: there was no synchronous Redis projection; the persisted Outbox
	// alone supplies the frozen input to the normal control task authority.
	task, err := store.Ensure(context.Background(), asynccontrol.Spec{Kind: readprotocol.TaskKind, SemanticKey: "projection:" + bundle.OperationID.String(), OwnerKey: owner.String(), ResourceKey: folder.String(), ShardKey: owner.String(), Input: event.Payload}, "event:test")
	if err != nil {
		t.Fatal(err)
	}
	reserved, ok, err := store.Reserve(context.Background(), "cache")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	task, ok, err = store.Claim(context.Background(), reserved.Notice())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	client := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR")})
	defer client.Close()
	cache := readcache.New(db, client, readcache.Defaults())
	if err := cache.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	worker := &Worker{Sources: map[string]Source{"core": {Read: db, Write: db, Cache: cache}}}
	boom := errors.New("injected crash")
	worker.AfterLua = func() error { return boom }
	if _, _, err := worker.Execute(context.Background(), task); !errors.Is(err, boom) {
		t.Fatal("Q02", err)
	}
	if _, found, err := worker.Lookup(context.Background(), task); err != nil || found {
		t.Fatal("Q02 premature receipt", found, err)
	}
	if r, hit := cache.Get(context.Background(), bundle.Epoch, bundle.Scopes[0].Scope); !hit || r.Revision != bundle.Scopes[0].Revision {
		t.Fatal("Q02 Lua not applied", r, hit)
	}
	worker.AfterLua = nil
	worker.AfterReceipt = func() error { return boom }
	if _, _, err := worker.Execute(context.Background(), task); !errors.Is(err, boom) {
		t.Fatal("Q03", err)
	}
	completion, found, err := worker.Lookup(context.Background(), task)
	if err != nil || !found {
		t.Fatal("Q03 durable receipt missing", found, err)
	}
	if err := store.Complete(context.Background(), task, completion); err != nil {
		t.Fatal(err)
	}
	var current asynccontrol.Task
	control.First(&current, "id=?", task.ID)
	if current.State != asynccontrol.Done {
		t.Fatal("Q03", current.State)
	}
	client.Close() // A durable receipt can still prove completion without Redis.
	if _, found, err := worker.Lookup(context.Background(), task); err != nil || !found {
		t.Fatal("Q03 repeated Redis", found, err)
	}
	missing := task
	missing.ID = uuid.New()
	missing.SemanticKey = "missing"
	missing.Phase = "reconcile"
	if _, found, err := worker.Lookup(context.Background(), missing); err != nil || found {
		t.Fatal(err, found)
	}
	if _, _, err := worker.Execute(context.Background(), missing); !errors.Is(err, asynccontrol.ErrReceiptMissing) {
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
	relay := &asynccontrol.Relay{Business: db, Source: "ai-cache-primary", SourceTable: "ai_cache_projection_outbox", Rows: 100, Bytes: 1 << 20}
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
	var b readprotocol.Bundle
	if err := json.Unmarshal(events[0].Payload, &b); err != nil || b.Scopes[0].Revision != "1" {
		t.Fatal("AI transaction duplicated revision", b, err)
	}
	for _, event := range events {
		if specs, err := PlanAI(ctx, event); err != nil || len(specs) != 1 {
			t.Fatal(specs, err)
		}
	}
	control := testdb.Control(t)
	pool, _ := control.DB()
	pool.SetMaxOpenConns(1)
	if err := control.Exec("SET bx.coordination_protocol='v3'; UPDATE control_settings SET value='v3' WHERE key='coordination_protocol'").Error; err != nil {
		t.Fatal(err)
	}
	store := asynccontrol.New(control)
	store.ProtocolVersion = 3
	relay.Control = store
	relay.ModuleName = "relay:ai-cache-primary"
	relay.Plan = PlanAI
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
	if err := db.Exec("UPDATE ai_cache_projection_outbox SET created_at=clock_timestamp()-interval '1 day'").Error; err != nil {
		t.Fatal(err)
	}
	if err := MaintainAIEvents(ctx, db, store, 100, time.Second); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	db.Table("ai_cache_projection_outbox").Count(&remaining)
	if remaining != 1 {
		t.Fatal("AI outbox maintenance crossed its own accepted position", remaining)
	}
}
