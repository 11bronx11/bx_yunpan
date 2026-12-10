package asynccontrol

import (
	"context"
	"encoding/json"
	"errors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testPlan() TaskPlan {
	node := func(key string, requires ...string) PlanNode {
		return PlanNode{Key: key, Kind: "multipart.create", ResourceKey: "object:a", ShardKey: "object:a", Input: json.RawMessage(`{"input":1}`), Requires: requires}
	}
	return TaskPlan{ID: uuid.New(), Version: 1, Deadline: time.Now().UTC().Add(time.Hour),
		Nodes: []PlanNode{node("a"), node("b", "a"), node("c", "a"), node("d", "b", "c")}}
}

func TestTaskPlanValidation(t *testing.T) {
	registry := CoreRegistry()
	for _, tc := range []struct {
		name   string
		change func(*TaskPlan)
	}{
		{"valid", nil},
		{"duplicate", func(p *TaskPlan) { p.Nodes[1].Key = "a" }},
		{"unknown predecessor", func(p *TaskPlan) { p.Nodes[1].Requires = []string{"missing"} }},
		{"duplicate predecessor", func(p *TaskPlan) { p.Nodes[1].Requires = []string{"a", "a"} }},
		{"cycle", func(p *TaskPlan) { p.Nodes[0].Requires = []string{"d"} }},
		{"wrong domain", func(p *TaskPlan) { p.Nodes[0].Kind = "cache.ai.version.publish" }},
		{"unregistered kind", func(p *TaskPlan) { p.Nodes[0].Kind = "unknown" }},
		{"node limit", func(p *TaskPlan) { p.Nodes = make([]PlanNode, MaxPlanNodes+1) }},
		{"unreachable due time", func(p *TaskPlan) { p.Nodes[2].NotBefore = p.Deadline }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := testPlan()
			if tc.change != nil {
				tc.change(&plan)
			}
			payload, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = registry.parsePlan(payload, EffectCore)
			if tc.change == nil && err != nil || tc.change != nil && !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
		})
	}
}

func TestTaskPlanRelayAndDependencies(t *testing.T) {
	s, business := schemaStore(t, "../../control-migrations", true)
	ctx := context.Background()
	relay := &Relay{Control: s, Business: business, Source: "business-primary", Rows: 10, Bytes: maxPlanBytes, PlanDomain: EffectCore}
	token, ok, err := s.AcquireModule(ctx, "relay", "test")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	plan := testPlan()
	submit := func(p TaskPlan) {
		t.Helper()
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := business.Exec("INSERT INTO outbox_events(id,aggregate_id,event_type,payload,task_plan) VALUES(?,?,?,?::jsonb,?::jsonb)", uuid.New(), p.ID, TaskPlanEvent, string(body), string(body)).Error; err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			n, err := relay.Step(ctx, token)
			if err != nil || n > 1 {
				t.Fatal(n, err)
			}
			if n == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("outbox transaction remained behind xmin")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	task := func(key, state string) Task {
		t.Helper()
		row, err := s.ChainTask(ctx, EffectCore, plan.ID, key)
		if err != nil || row.State != state {
			t.Fatalf("%s: state=%s want=%s err=%v", key, row.State, state, err)
		}
		return row
	}
	finish := func(row Task, outcome string) {
		t.Helper()
		c := Completion{TaskID: row.ID, ContractVersion: row.ContractVersion, InputDigest: row.InputDigest, Outcome: outcome}
		for range 2 {
			if err := s.Complete(ctx, row, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	submit(plan)
	root := dispatch(t, s, task("a", Pending))
	submit(plan)
	if actual := task("a", Running); actual.Attempts != 1 || actual.Dispatches != 1 || actual.ID != root.ID {
		t.Fatalf("replay changed consumed budget: %+v", actual)
	}
	for _, key := range []string{"b", "c", "d"} {
		if actual := task(key, Waiting); actual.Attempts != 0 || actual.Dispatches != 0 {
			t.Fatal("waiting node consumed budget")
		}
	}
	finish(root, Succeeded)
	var quarantined int64
	if err := s.DB.Table("quarantines").Where("task_id=?", root.ID).Count(&quarantined).Error; err != nil || quarantined != 0 {
		t.Fatal("successful task was quarantined", quarantined, err)
	}
	task("b", Pending)
	task("c", Pending)
	task("d", Waiting)
	left, right := dispatch(t, s, root), dispatch(t, s, root)
	finish(left, Succeeded)
	task("d", Waiting)
	finish(right, Failed)
	if actual := task("d", Done); actual.Outcome != Skipped || actual.Attempts != 0 || actual.LastError == "" {
		t.Fatalf("failed predecessor: %+v", actual)
	}

	plan.Nodes[0].Input = json.RawMessage(`{"input":2}`)
	submit(plan)
	var conflicts int64
	if err := s.DB.Table("event_inbox").Where("status=?", Quarantined).Count(&conflicts).Error; err != nil || conflicts != 1 {
		t.Fatal(conflicts, err)
	}
	plan = testPlan()
	submit(plan)
	finish(dispatch(t, s, task("a", Pending)), Succeeded)
	left, right = dispatch(t, s, root), dispatch(t, s, root)
	// Use an independent connection to the same fixture schema so the join
	// commits race at PostgreSQL rather than serializing in database/sql.
	var schema string
	if err := s.DB.Raw("SELECT current_schema()").Scan(&schema).Error; err != nil {
		t.Fatal(err)
	}
	other, err := gorm.Open(postgres.Open(os.Getenv("TEST_CONTROL_POSTGRES_DSN")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := other.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := other.Exec(`SET search_path TO "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	var group sync.WaitGroup
	for i, row := range []Task{left, right} {
		store := s
		if i == 1 {
			store = New(other)
		}
		group.Go(func() {
			<-start
			errs <- store.Complete(ctx, row, Completion{TaskID: row.ID, ContractVersion: 1, InputDigest: row.InputDigest, Outcome: Succeeded})
		})
	}
	close(start)
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if actual := task("d", Pending); actual.DispatchGeneration != 1 || actual.Attempts != 0 || actual.Dispatches != 0 {
		t.Fatalf("parallel predecessors released the join incorrectly: %+v", actual)
	}

	plan = testPlan()
	plan.Deadline = time.Now().Add(-time.Minute).UTC()
	submit(plan)
	if err := s.Recover(ctx, 25); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"a", "b", "c", "d"} {
		if actual := task(key, Done); actual.Outcome != Skipped || actual.Attempts != 0 || actual.Dispatches != 0 {
			t.Fatalf("never executed expired node: %+v", actual)
		}
	}

}

func TestTaskPlanQuarantinesTerminalFailures(t *testing.T) {
	for _, budget := range []string{"execution", "publication", "permanent", "deadline", "failed", "rejected", "superseded"} {
		t.Run(budget, func(t *testing.T) {
			s := directStore(t)
			if budget == "execution" {
				s.MaxAttempts = 1
			}
			if budget == "publication" {
				s.MaxDispatches = 1
			}
			ctx := context.Background()
			plan := testPlan()
			body, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			_, digest, err := s.Registry.parsePlan(body, EffectCore)
			if err != nil {
				t.Fatal(err)
			}
			event := Event{ID: uuid.New(), EventType: TaskPlanEvent, AggregateID: plan.ID, Payload: body}
			if err := s.DB.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`INSERT INTO event_inbox(id,event_type,aggregate_id,input_digest,payload,plan,status,source_xid,source_seq)
 VALUES(?,?,?,?,?::jsonb,'{}','accepted',pg_current_xact_id(),1)`, event.ID, event.EventType, event.AggregateID, digest, string(body)).Error; err != nil {
					return err
				}
				return s.acceptPlan(tx, plan, EffectCore, digest, event)
			}); err != nil {
				t.Fatal(err)
			}
			root, err := s.ChainTask(ctx, EffectCore, plan.ID, "a")
			if err != nil {
				t.Fatal(err)
			}

			wantState, wantOutcome, wantReason, wantPreviousError := Stopped, ExecutionAttemptsExhausted, ExecutionAttemptsExhausted, "source write failed"
			switch budget {
			case "execution", "permanent":
				if budget == "permanent" {
					wantOutcome, wantReason = PermanentFailure, PermanentFailure
				}
				claimed := dispatch(t, s, root)
				if err := s.Fail(ctx, claimed, errors.New(wantPreviousError), budget == "permanent"); err != nil {
					t.Fatal(err)
				}
				var count int64
				if err := s.DB.Table("quarantines").Count(&count).Error; err != nil || count != 0 {
					t.Fatal("isolated before final receipt lookup", count, err)
				}
				claimed = dispatch(t, s, root)
				if claimed.Phase != "reconcile" || claimed.Attempts != 1 || claimed.Dispatches != 2 {
					t.Fatal("unexpected final receipt check", claimed.Phase, claimed.Attempts, claimed.Dispatches)
				}
				if err := s.Fail(ctx, claimed, ErrReceiptMissing, false); err != nil {
					t.Fatal(err)
				}
			case "publication":
				wantState, wantOutcome, wantReason, wantPreviousError = Done, Skipped, DispatchAttemptsExhausted, "publisher unavailable"
				reserved, ok, err := s.Reserve(ctx, root.Queue)
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				if err := s.Published(ctx, reserved, errors.New("publisher unavailable")); err != nil {
					t.Fatal(err)
				}
			case "deadline":
				wantState, wantOutcome, wantReason, wantPreviousError = Done, Skipped, DeadlineExceeded, ""
				if err := s.DB.Model(&Task{}).Where("id=?", root.ID).Update("deadline", gorm.Expr("clock_timestamp()-interval '1 second'")).Error; err != nil {
					t.Fatal(err)
				}
			case Failed, Rejected, Superseded:
				wantState, wantOutcome, wantReason, wantPreviousError = Done, budget, budget, ""
				claimed := dispatch(t, s, root)
				c := completion(claimed)
				c.Outcome = budget
				for range 2 {
					if err := s.Complete(ctx, claimed, c); err != nil {
						t.Fatal(err)
					}
				}
			}
			for range 2 {
				if err := s.Recover(ctx, 10); err != nil {
					t.Fatal(err)
				}
			}
			root, err = s.ChainTask(ctx, EffectCore, plan.ID, "a")
			if err != nil || root.State != wantState || root.Outcome != wantOutcome {
				t.Fatal("unexpected task outcome", root.State, root.Outcome, err)
			}
			var records []struct{ Identity, Reason, PreviousError, ChainID string }
			if err := s.DB.Table("quarantines").Select("identity,reason,details->>'previous_error' AS previous_error,details->>'chain_id' AS chain_id").Where("task_id=?", root.ID).Find(&records).Error; err != nil {
				t.Fatal(err)
			}
			if len(records) != 1 || records[0].Identity != "task:"+root.ID.String() || records[0].Reason != wantReason || records[0].PreviousError != wantPreviousError || records[0].ChainID != plan.ID.String() {
				t.Fatal("unexpected quarantine records", records)
			}
			var quarantined int64
			if err := s.DB.Table("quarantines").Where("reason=?", PredecessorFailed).Count(&quarantined).Error; err != nil || quarantined != int64(len(plan.Nodes)-1) {
				t.Fatal("missing quarantine records for blocked successors", quarantined, err)
			}
			var skipped int64
			if err := s.DB.Model(&Task{}).Where("chain_id=? AND id<>? AND state='done' AND outcome='skipped' AND attempts=0 AND dispatches=0", plan.ID, root.ID).Count(&skipped).Error; err != nil || skipped != int64(len(plan.Nodes)-1) {
				t.Fatal("dependent tasks were not skipped", skipped, err)
			}
		})
	}
}
