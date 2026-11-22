package asynccontrol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestSchedulerRecoveryContinuesDuringBlockedPublication(t *testing.T) {
	for _, protocol := range []int{2, 3} {
		t.Run(fmt.Sprintf("v%d", protocol), func(t *testing.T) {
			s, _ := testStore(t)
			s.ProtocolVersion = protocol
			s.DB = faultControlPool(t, s, "")
			if err := s.DB.Exec(fmt.Sprintf("SET bx.coordination_protocol='v%d'", protocol)).Error; err != nil {
				t.Fatal(err)
			}
			s.Lease, s.RecoveryInterval = 3*time.Second, 20*time.Millisecond
			b := testBroker(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			task, err := s.Ensure(ctx, spec("blocked-publication"), "test")
			if err != nil {
				t.Fatal(err)
			}
			// Hold the actual broker publisher gate; database recovery must continue.
			b.gate <- struct{}{}
			done := make(chan error, 1)
			go func() { done <- s.RunScheduler(ctx, b, "leader", slog.New(slog.NewTextHandler(io.Discard, nil))) }()
			defer func() { cancel(); <-b.gate; <-done }()
			waitScheduler(t, ctx, func() bool {
				var n int64
				if protocol == 3 {
					return s.DB.Model(&Task{}).Where("id=? AND dispatch_state='publishing'", task.ID).Count(&n).Error == nil && n == 1
				}
				return s.DB.Table("task_deliveries").Where("task_id=? AND state='publishing'", task.ID).Count(&n).Error == nil && n == 1
			})
			expired, err := s.Ensure(ctx, spec("expired-during-blocked-publication"), "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Model(&Task{}).Where("id=?", expired.ID).Update("deadline", gorm.Expr("clock_timestamp()-interval '1 second'")).Error; err != nil {
				t.Fatal(err)
			}
			waitScheduler(t, ctx, func() bool {
				var current Task
				if s.DB.First(&current, "id=?", expired.ID).Error != nil {
					return false
				}
				want := current.State == Stopped
				if protocol == 3 {
					want = current.Phase == "reconcile"
				}
				if want && (current.Attempts != 0 || current.Dispatches != 0) {
					t.Error("expired work consumed execution or publication budget")
				}
				return want
			})
		})
	}
}

func TestSchedulerExpiredLeaderLeavesTasksUnchanged(t *testing.T) {
	for _, protocol := range []int{2, 3} {
		t.Run(fmt.Sprintf("v%d", protocol), func(t *testing.T) {
			s, _ := testStore(t)
			s.ProtocolVersion = protocol
			s.DB = faultControlPool(t, s, "")
			if err := s.DB.Exec(fmt.Sprintf("SET bx.coordination_protocol='v%d'", protocol)).Error; err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			for _, key := range []string{"eligible", "expired"} {
				if _, err := s.Ensure(ctx, spec(key), "test"); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.DB.Model(&Task{}).Where("semantic_key=?", "expired").Update("deadline", gorm.Expr("clock_timestamp()-interval '1 second'")).Error; err != nil {
				t.Fatal(err)
			}
			token, ok, err := s.AcquireModule(ctx, schedulerModule, "expired-leader")
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if err := s.DB.Exec("UPDATE module_leases SET lease_until=clock_timestamp()-interval '1 second' WHERE name=?", schedulerModule).Error; err != nil {
				t.Fatal(err)
			}
			// No successor has taken over: expiry alone must reject the old holder.
			for _, tokens := range [][]uuid.UUID{{token}, {uuid.Nil}, {token, token}} {
				if _, ok, err := s.Reserve(ctx, "upload", tokens...); ok || !errors.Is(err, ErrLost) {
					t.Fatal("invalid leader reserved work", ok, err)
				}
				if err := s.Recover(ctx, 100, tokens...); !errors.Is(err, ErrLost) {
					t.Fatal("invalid leader recovered work", err)
				}
			}
			var changed int64
			if err := s.DB.Model(&Task{}).Where("state<>? OR phase<>? OR dispatches<>0 OR attempts<>0 OR dispatch_generation<>1", Pending, map[int]string{2: "compute", 3: "execute"}[protocol]).Count(&changed).Error; err != nil || changed != 0 {
				t.Fatal("rejected scheduler changed tasks", changed, err)
			}
		})
	}
}

func TestDirectRecoveryRotatesAllCategoriesUnderBacklog(t *testing.T) {
	s := directStore(t)
	ctx := context.Background()
	groups := [][]Task{nil, nil, nil, nil}
	for group := range groups {
		for i := range 4 {
			task, err := s.Ensure(ctx, spec(fmt.Sprintf("category-%d/%d", group, i)), "test")
			if err != nil {
				t.Fatal(err)
			}
			updates := []map[string]any{
				{"state": Running, "attempts": 1, "lease_until": gorm.Expr("clock_timestamp()-interval '1 second'")},
				{"deadline": gorm.Expr("clock_timestamp()-interval '1 second'")},
				{"phase": "reconcile", "receipt_check_deadline": gorm.Expr("clock_timestamp()-interval '1 second'")},
				{"dispatches": task.MaxDispatches},
			}[group]
			if err := s.DB.Model(&Task{}).Where("id=?", task.ID).Updates(updates).Error; err != nil {
				t.Fatal(err)
			}
			groups[group] = append(groups[group], task)
		}
	}
	for sweep := range 4 {
		if err := s.Recover(ctx, 1); err != nil {
			t.Fatal(err)
		}
		var changed int64
		if err := s.DB.Model(&Task{}).Where("dispatch_generation>1 OR state=?", Stopped).Count(&changed).Error; err != nil || changed != int64(sweep+1) {
			t.Fatal("one sweep exceeded its batch", sweep, changed, err)
		}
	}
	for group, tasks := range groups {
		changed := 0
		for _, task := range tasks {
			var current Task
			if err := s.DB.First(&current, "id=?", task.ID).Error; err != nil {
				t.Fatal(err)
			}
			if current.DispatchGeneration != task.DispatchGeneration || current.State == Stopped {
				changed++
			}
		}
		if changed != 1 {
			t.Fatalf("category %d starved or exceeded its turn: recovered=%d", group, changed)
		}
	}
}

func TestDirectRecoveryResumesAfterOneCategoryRollsBack(t *testing.T) {
	s := directStore(t)
	ctx := context.Background()
	lease, err := s.Ensure(ctx, spec("lease-before-failed-category"), "test")
	if err != nil {
		t.Fatal(err)
	}
	deadline, err := s.Ensure(ctx, spec("failed-deadline-category"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&Task{}).Where("id=?", lease.ID).Updates(map[string]any{"state": Running, "attempts": 1, "lease_until": gorm.Expr("clock_timestamp()-interval '1 second'")}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&Task{}).Where("id=?", deadline.ID).Update("deadline", gorm.Expr("clock_timestamp()-interval '1 second'")).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Exec(`CREATE FUNCTION reject_deadline_recovery() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF OLD.semantic_key='failed-deadline-category' THEN RAISE EXCEPTION 'injected category failure'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER reject_deadline_recovery BEFORE UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION reject_deadline_recovery()`).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(ctx, 2); err == nil {
		t.Fatal("failed category was reported as recovered")
	}
	var first, failed Task
	if err := s.DB.First(&first, "id=?", lease.ID).Error; err != nil || first.State != Pending || first.DispatchGeneration != lease.DispatchGeneration+1 {
		t.Fatal("earlier category did not commit independently", first.State, first.DispatchGeneration, err)
	}
	if err := s.DB.First(&failed, "id=?", deadline.ID).Error; err != nil || failed.Phase != "execute" || failed.DispatchGeneration != deadline.DispatchGeneration {
		t.Fatal("failed category escaped rollback", failed.Phase, failed.DispatchGeneration, err)
	}
	if err := s.DB.Exec("DROP TRIGGER reject_deadline_recovery ON tasks").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.First(&failed, "id=?", deadline.ID).Error; err != nil || failed.Phase != "reconcile" || failed.DispatchGeneration != deadline.DispatchGeneration+1 {
		t.Fatal("rolled-back category did not resume", failed.Phase, failed.DispatchGeneration, err)
	}
	if err := s.DB.First(&first, "id=?", lease.ID).Error; err != nil || first.DispatchGeneration != lease.DispatchGeneration+1 {
		t.Fatal("resumed sweep recovered the committed category twice", first.DispatchGeneration, err)
	}
}
