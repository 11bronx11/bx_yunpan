package asyncjobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/aisystem"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asyncjobs"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type retirementClient struct {
	pbv2.AICommandServiceClient
	target            *aisystem.Command
	calls             int
	dropFirstResponse bool
	unavailable       bool
}

func (c *retirementClient) RetireObject(ctx context.Context, r *pbv2.RetireObjectRequest, _ ...grpc.CallOption) (*pbv2.RetireObjectResponse, error) {
	c.calls++
	if c.unavailable {
		return nil, status.Error(codes.Unavailable, "fixture outage")
	}
	result, err := c.target.RetireObject(ctx, r)
	if err == nil && c.dropFirstResponse && c.calls == 1 {
		return nil, status.Error(codes.DeadlineExceeded, "fixture lost committed response")
	}
	return result, err
}

func TestRetirementRPCRecoversBothConfirmations(t *testing.T) {
	ctx := context.Background()
	business, ai := testdb.Business(t), testdb.AI(t)
	s := asynccontrol.New(testdb.Control(t))
	s.RetryBase = time.Millisecond
	s.MaxAttempts = 2
	client := &retirementClient{target: &aisystem.Command{DB: ai, TaskLifetime: time.Hour}, dropFirstResponse: true}
	worker := &asyncjobs.RPCWorker{Committer: &asyncjobs.Committer{Business: business, Control: s}, AI: client}
	event := uuid.New()
	tomb := aiprotocol.Tombstone{ObjectID: uuid.New(), ContentGeneration: 1, LifecycleRevision: 3}
	if err := business.Transaction(func(tx *gorm.DB) error { return outbox.AddRetirementTask(tx, event, tomb) }); err != nil {
		t.Fatal(err)
	}
	relay := &asynccontrol.Relay{Control: s, Business: business, Source: "business-primary", Rows: 10, Bytes: 1 << 20, PlanDomain: asynccontrol.EffectCore}
	module, ok, err := s.AcquireModule(ctx, "relay", "fixture")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := relay.Step(ctx, module); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	claim := func() asynccontrol.Task {
		t.Helper()
		var notice asynccontrol.Notice
		var found bool
		wait := time.Now().Add(time.Second)
		for !found && time.Now().Before(wait) {
			task, ok, err := s.Reserve(ctx, "core-rpc")
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				notice, found = task.Notice(), true
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !found {
			t.Fatal("no due RPC task")
		}
		task, ok, err := s.Claim(ctx, notice)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		return task
	}
	first := claim()
	if _, _, err := worker.Execute(ctx, first); err == nil {
		t.Fatal("lost response did not trigger retry")
	} else if err := s.Fail(ctx, first, err, false); err != nil {
		t.Fatal(err)
	}
	second := claim()
	if second.ID != first.ID || second.Attempts != 2 {
		t.Fatal(second.ID, second.Attempts)
	}
	got, _, err := worker.Execute(ctx, second)
	if err != nil || got.Outcome != asynccontrol.Succeeded {
		t.Fatal(got, err)
	}
	// Lose Store.Complete after the Core receipt. An expired execution lease
	// must produce a result-only retry because this was the last compute attempt.
	if err := s.DB.Model(&asynccontrol.Task{}).Where("id=?", second.ID).Update("lease_until", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(ctx, 10); err != nil {
		t.Fatal(err)
	}
	replay := claim()
	if replay.ID != first.ID || replay.Phase != "reconcile" {
		t.Fatal(replay.ID, replay.Phase)
	}
	completion, ok, err := worker.Lookup(ctx, replay)
	if !ok || err != nil || completion.Outcome != asynccontrol.Succeeded {
		t.Fatal(completion, ok, err)
	}
	if err := s.Complete(ctx, second, got); !errors.Is(err, asynccontrol.ErrLost) {
		t.Fatal("old token", err)
	}
	if err := s.Complete(ctx, replay, completion); err != nil {
		t.Fatal(err)
	}
	var receipts int64
	if err := ai.Table("ai_retire_receipts").Where("event_id=?", event).Count(&receipts).Error; err != nil || receipts != 1 || client.calls != 2 {
		t.Fatal(receipts, client.calls, err)
	}

	before := client.calls
	client.unavailable = true
	s.MaxAttempts = 1
	event = uuid.New()
	tomb.ObjectID = uuid.New()
	if err := business.Transaction(func(tx *gorm.DB) error { return outbox.AddRetirementTask(tx, event, tomb) }); err != nil {
		t.Fatal(err)
	}
	if n, err := relay.Step(ctx, module); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	failed := claim()
	_, _, runErr := worker.Execute(ctx, failed)
	if runErr == nil {
		t.Fatal("fixture unavailable accepted")
	}
	if err := s.Fail(ctx, failed, runErr, false); err != nil {
		t.Fatal(err)
	}
	unknown := claim()
	if _, ok, err := worker.Lookup(ctx, unknown); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := s.Fail(ctx, unknown, asynccontrol.ErrReceiptMissing, true); err != nil {
		t.Fatal(err)
	}
	var quarantined int64
	if err := s.DB.Table("quarantines").Where("task_id=?", failed.ID).Count(&quarantined).Error; err != nil || quarantined != 1 {
		t.Fatal(quarantined, err)
	}
	planner := &asyncjobs.Planner{}
	retry, err := planner.Redo(ctx, s, failed.ID, "fixture restored AI")
	if err != nil || retry.ChainID == nil || retry.ParentID == nil || *retry.ParentID != failed.ID || retry.InputDigest != failed.InputDigest {
		t.Fatal(retry, err)
	}
	client.unavailable = false
	actual := claim()
	if actual.ID != retry.ID {
		t.Fatal(actual.ID, retry.ID)
	}
	c, _, err := worker.Execute(ctx, actual)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(ctx, actual, c); err != nil {
		t.Fatal(err)
	}
	if err := ai.Table("ai_retire_receipts").Where("event_id=?", event).Count(&receipts).Error; err != nil || receipts != 1 || client.calls != before+2 {
		t.Fatal(receipts, client.calls, err)
	}

}

func TestIndexRPCReplaysAfterLostResponse(t *testing.T) {
	ctx := context.Background()
	business := testdb.Business(t)
	store := asynccontrol.New(testdb.Control(t))
	store.RetryBase = time.Millisecond
	object, entry := uuid.New(), uuid.New()
	if err := business.Transaction(func(tx *gorm.DB) error {
		return outbox.AddIndexTask(tx, entry, object, 1)
	}); err != nil {
		t.Fatal(err)
	}
	relay := asynccontrol.Relay{Control: store, Business: business, Source: "business-primary",
		PlanDomain: asynccontrol.EffectCore, Rows: 10, Bytes: 1 << 20}
	token, ok, err := store.AcquireModule(ctx, "relay", "index-test")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := relay.Step(ctx, token); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	claim := func() asynccontrol.Task {
		t.Helper()
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
			reserved, ok, err := store.Reserve(ctx, "core-rpc")
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				task, ok, err := store.Claim(ctx, reserved.Notice())
				if err != nil || !ok || task.ChainID == nil {
					t.Fatal(task, ok, err)
				}
				return task
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("index task was not dispatched")
		return asynccontrol.Task{}
	}
	calls := 0
	worker := asyncjobs.RPCWorker{Committer: &asyncjobs.Committer{Business: business, Control: store},
		Index: func(_ context.Context, got uuid.UUID, generation int64) error {
			if got != object || generation != 1 {
				t.Fatal(got, generation)
			}
			calls++
			if calls == 1 {
				return status.Error(codes.Unavailable, "lost response")
			}
			return nil
		},
	}
	first := claim()
	_, _, err = worker.Execute(ctx, first)
	if err == nil {
		t.Fatal("lost response was accepted")
	}
	if err := store.Fail(ctx, first, err, false); err != nil {
		t.Fatal(err)
	}
	task := claim()
	if task.ID != first.ID || task.Attempts != 2 {
		t.Fatal(task.ID, task.Attempts)
	}
	c, _, err := worker.Execute(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	replay, found, err := worker.Lookup(ctx, task)
	if err != nil || !found || replay.Outcome != c.Outcome || calls != 2 {
		t.Fatal(replay, found, calls, err)
	}
	if err := store.Complete(ctx, task, replay); err != nil {
		t.Fatal(err)
	}
}
