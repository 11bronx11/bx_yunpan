package asynccontrol

import (
	"context"
	"errors"
	"fmt"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

func TestReserveDoesNotDependOnRecoverySweep(t *testing.T) {
	for _, protocol := range []int{2, 3} {
		for _, name := range []string{"deadline", "attempts", "receipt-expired", "receipt-live", "commit-live", "commit-no-deadline", "commit-exhausted"} {
			if protocol == 3 && strings.HasPrefix(name, "commit-") {
				continue
			}
			t.Run(fmt.Sprintf("v%d/%s", protocol, name), func(t *testing.T) {
				s := testStoreForProtocol(t, protocol)
				task, err := s.Ensure(context.Background(), spec(name), "test")
				if err != nil {
					t.Fatal(err)
				}
				updates := map[string]any{"deadline": gorm.Expr("clock_timestamp()-interval '1 second'")}
				want := false
				switch name {
				case "attempts":
					updates = map[string]any{"attempts": task.MaxAttempts}
				case "receipt-expired", "receipt-live":
					updates["phase"] = "reconcile"
					column := "commit_deadline"
					if protocol == 3 {
						column = "receipt_check_deadline"
					}
					updates[column] = gorm.Expr("clock_timestamp()-interval '1 second'")
					if name == "receipt-live" {
						updates[column] = gorm.Expr("clock_timestamp()+interval '1 minute'")
						updates["attempts"] = task.MaxAttempts
						want = true
					}
				case "commit-live", "commit-no-deadline", "commit-exhausted":
					claimed := dispatch(t, s, task)
					if _, err := s.SaveResult(context.Background(), claimed, []byte(`{"ok":true}`)); err != nil {
						t.Fatal(err)
					}
					updates["state"] = Pending
					updates["commit_deadline"] = gorm.Expr("clock_timestamp()+interval '1 minute'")
					if err := s.DB.Exec("UPDATE task_deliveries SET state='pending' WHERE task_id=?", task.ID).Error; err != nil {
						t.Fatal(err)
					}
					want = name != "commit-exhausted"
					if name == "commit-no-deadline" {
						updates["commit_deadline"] = nil
					}
					if !want {
						updates["commit_attempts"] = task.MaxCommitAttempts
					}
				}
				if err := s.DB.Model(&Task{}).Where("id=?", task.ID).Updates(updates).Error; err != nil {
					t.Fatal(err)
				}
				if _, ok, err := s.Reserve(context.Background(), task.Queue); err != nil || ok != want {
					t.Fatalf("reserve without a recovery sweep: claimed=%v want=%v err=%v", ok, want, err)
				}
				var current Task
				if err := s.DB.First(&current, "id=?", task.ID).Error; err != nil {
					t.Fatal(err)
				}
				if !want && current.Dispatches != task.Dispatches && name != "commit-exhausted" {
					t.Fatal("ineligible task consumed publication budget")
				}
				if name == "commit-exhausted" {
					if err := s.Recover(context.Background(), 100); err != nil {
						t.Fatal(err)
					}
					if err := s.DB.First(&current, "id=?", task.ID).Error; err != nil || current.Phase != "reconcile" {
						t.Fatal("exhausted commit was stranded until its deadline", current.Phase, err)
					}
					if _, ok, err := s.Reserve(context.Background(), task.Queue); err != nil || !ok {
						t.Fatal("final receipt check was not publishable", ok, err)
					}
				}
			})
		}
	}
}

func TestDirectRecoveryCategoriesPreserveStateMachine(t *testing.T) {
	for _, name := range []string{"running-expired", "running-live", "deadline", "attempts", "receipt", "receipt-missing-deadline", "receipt-already-claimed", "receipt-live", "publish-expired", "publish-live", "confirmed", "healthy"} {
		t.Run(name, func(t *testing.T) {
			s := directStore(t)
			task, err := s.Ensure(context.Background(), spec(name), "test")
			if err != nil {
				t.Fatal(err)
			}
			updates := map[string]any{}
			wantState, wantPhase, wantGeneration := Pending, "execute", task.DispatchGeneration
			switch name {
			case "running-expired", "running-live":
				updates["state"], updates["attempts"] = Running, 1
				updates["lease_until"] = gorm.Expr("clock_timestamp()-interval '1 second'")
				wantGeneration++
				if name == "running-live" {
					updates["lease_until"] = gorm.Expr("clock_timestamp()+interval '1 minute'")
					wantState, wantGeneration = Running, task.DispatchGeneration
				}
			case "deadline", "attempts":
				if name == "deadline" {
					updates["deadline"] = gorm.Expr("clock_timestamp()-interval '1 second'")
				} else {
					updates["attempts"] = task.MaxAttempts
				}
				wantPhase = "reconcile"
				wantGeneration++
			case "receipt", "receipt-missing-deadline", "receipt-already-claimed", "receipt-live":
				updates["phase"] = "reconcile"
				updates["receipt_check_deadline"] = gorm.Expr("clock_timestamp()-interval '1 second'")
				wantState, wantPhase = Stopped, "reconcile"
				if name == "receipt-missing-deadline" {
					updates["receipt_check_deadline"] = nil
				} else if name != "receipt" {
					updates["receipt_check_deadline"] = gorm.Expr("clock_timestamp()+interval '1 minute'")
					updates["receipt_check_claimed"] = name == "receipt-already-claimed"
					if name == "receipt-live" {
						wantState = Pending
					}
				}
			case "publish-expired", "publish-live", "confirmed":
				updates["dispatches"], updates["dispatch_state"] = task.MaxDispatches, "publishing"
				updates["publish_lease_until"] = gorm.Expr("clock_timestamp()-interval '1 second'")
				if name == "publish-expired" {
					wantState = Stopped
				} else if name == "publish-live" {
					updates["publish_lease_until"] = gorm.Expr("clock_timestamp()+interval '1 minute'")
				} else {
					updates["dispatch_state"] = "confirmed"
				}
			}
			if len(updates) > 0 {
				if err := s.DB.Model(&Task{}).Where("id=?", task.ID).Updates(updates).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Recover(context.Background(), 100); err != nil {
				t.Fatal(err)
			}
			var got Task
			if err := s.DB.First(&got, "id=?", task.ID).Error; err != nil {
				t.Fatal(err)
			}
			if got.State != wantState || got.Phase != wantPhase || got.DispatchGeneration != wantGeneration {
				t.Fatalf("unexpected recovery: state=%s phase=%s dispatch_generation=%d", got.State, got.Phase, got.DispatchGeneration)
			}
			if wantState == Stopped {
				wantOutcome := NoResult
				if name == "publish-expired" {
					wantOutcome = DispatchAttemptsExhausted
				}
				if got.Outcome != wantOutcome || got.FailureReason != wantOutcome {
					t.Fatal("unexpected reason for stopping", got.Outcome, got.FailureReason)
				}
			}
		})
	}
}

func TestDirectRecoveryBoundsBatchAndRotatesCategories(t *testing.T) {
	s := directStore(t)
	ctx := context.Background()
	for n := 0; n < 6; n++ {
		task, err := s.Ensure(ctx, spec(fmt.Sprintf("lost-%d", n)), "test")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB.Model(&Task{}).Where("id=?", task.ID).Updates(map[string]any{"state": Running, "attempts": 1, "lease_until": gorm.Expr("clock_timestamp()-interval '1 second'")}).Error; err != nil {
			t.Fatal(err)
		}
	}
	due, err := s.Ensure(ctx, spec("deadline-among-lost-leases"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&Task{}).Where("id=?", due.ID).Update("deadline", gorm.Expr("clock_timestamp()-interval '1 second'")).Error; err != nil {
		t.Fatal(err)
	}
	for sweep := 0; sweep < 2; sweep++ {
		if err := s.Recover(ctx, 1); err != nil {
			t.Fatal(err)
		}
		var changed int64
		if err := s.DB.Model(&Task{}).Where("dispatch_generation>?", due.DispatchGeneration).Count(&changed).Error; err != nil || changed != int64(sweep+1) {
			t.Fatal("recovery exceeded its batch limit", changed, err)
		}
	}
	if err := s.DB.First(&due, "id=?", due.ID).Error; err != nil || due.Phase != "reconcile" {
		t.Fatal("expired leases starved the deadline category", due.Phase, err)
	}
}

func TestSchedulerRejectsLostLeader(t *testing.T) {
	for _, protocol := range []int{2, 3} {
		t.Run(fmt.Sprint(protocol), func(t *testing.T) {
			s := testStoreForProtocol(t, protocol)
			old, ok, err := s.AcquireModule(context.Background(), schedulerModule, "old")
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if err := s.DB.Exec("UPDATE module_leases SET lease_until=clock_timestamp()-interval '1 second' WHERE name=?", schedulerModule).Error; err != nil {
				t.Fatal(err)
			}
			if _, ok, err := s.AcquireModule(context.Background(), schedulerModule, "new"); err != nil || !ok {
				t.Fatal(ok, err)
			}
			if _, _, err := s.Reserve(context.Background(), "upload", old); !errors.Is(err, ErrLost) {
				t.Fatal("old scheduler reserved work", err)
			}
			if err := s.Recover(context.Background(), 100, old); !errors.Is(err, ErrLost) {
				t.Fatal("old scheduler recovered work", err)
			}
		})
	}
}

func TestSchedulerRecoveryMigrationRoundTripKeepsTasks(t *testing.T) {
	s, _ := testStore(t)
	s.ProtocolVersion = 3
	if err := s.DB.Exec(`SET bx.coordination_protocol='v3';
 ALTER TABLE tasks ALTER COLUMN protocol_version SET DEFAULT 3;
 UPDATE control_settings SET value='v3' WHERE key='coordination_protocol'`).Error; err != nil {
		t.Fatal(err)
	}
	task, err := s.Ensure(context.Background(), spec("migration-round-trip"), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, direction := range []string{"down", "up"} {
		body, err := os.ReadFile(filepath.Join(testdb.LegacyMigrations(t, "control-migrations"), "000007_scheduler_recovery."+direction+".sql"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB.Exec(string(body)).Error; err != nil {
			t.Fatal(direction, err)
		}
	}
	current := dispatch(t, s, task)
	if err := s.Complete(context.Background(), current, completion(current)); err != nil {
		t.Fatal("migration changed task execution", err)
	}
}

func parallelSchedulerStore(t *testing.T) *Store {
	t.Helper()
	base := directStore(t)
	var schema string
	if err := base.DB.Raw("SELECT current_schema()").Scan(&schema).Error; err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(os.Getenv("TEST_CONTROL_POSTGRES_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")

	u.RawQuery = q.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = pool.Close() })
	s := New(db)
	s.ProtocolVersion, s.Lease, s.RecoveryInterval = 3, 3*time.Second, 50*time.Millisecond
	return s
}

func waitScheduler(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	for ctx.Err() == nil {
		if condition() {
			return
		}
		Pause(ctx, 10*time.Millisecond)
	}
	t.Fatal("scheduler condition timed out")
}

func TestDirectRecoverySkipsLockedTaskAndRespectsRenewal(t *testing.T) {
	s := parallelSchedulerStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	task, err := s.Ensure(ctx, spec("concurrent-renewal"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&Task{}).Where("id=?", task.ID).Updates(map[string]any{"state": Running, "attempts": 1, "lease_until": gorm.Expr("clock_timestamp()-interval '1 second'")}).Error; err != nil {
		t.Fatal(err)
	}
	locked := s.DB.WithContext(ctx).Begin()
	defer locked.Rollback()
	if err := locked.Clauses(clause.Locking{Strength: "UPDATE"}).First(&Task{}, "id=?", task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(ctx, 100); err != nil {
		t.Fatal("recovery waited for a locked worker row", err)
	}
	if err := locked.Model(&Task{}).Where("id=?", task.ID).Update("lease_until", gorm.Expr("clock_timestamp()+interval '1 minute'")).Error; err != nil {
		t.Fatal(err)
	}
	if err := locked.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(ctx, 100); err != nil {
		t.Fatal(err)
	}
	var current Task
	if err := s.DB.First(&current, "id=?", task.ID).Error; err != nil || current.State != Running || current.DispatchGeneration != task.DispatchGeneration {
		t.Fatal("renewed task was recovered using an obsolete lease", current.State, err)
	}
}

func TestSchedulerPublishesWhileRecoveryIsBlocked(t *testing.T) {
	s := parallelSchedulerStore(t)
	b := testBroker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	task, err := s.Ensure(ctx, spec("publish-during-recovery"), "test")
	if err != nil {
		t.Fatal(err)
	}
	blocked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	if err := s.DB.Callback().Query().After("gorm:query").Register("test:block-recovery", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "lease_until<=statement_timestamp()") {
			once.Do(func() {
				close(blocked)
				select {
				case <-release:
				case <-tx.Statement.Context.Done():
				}
			})
		}
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.RunScheduler(ctx, b, "leader", slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	defer func() { close(release); cancel(); <-done }()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("recovery did not start")
	}
	waitScheduler(t, ctx, func() bool {
		var current Task
		return s.DB.First(&current, "id=?", task.ID).Error == nil && current.DispatchState == "confirmed"
	})
}

func TestSchedulerStandbyTakesOver(t *testing.T) {
	s := parallelSchedulerStore(t)
	b := testBroker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, stopFirst := context.WithCancel(ctx)
	done := make(chan error, 2)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { done <- s.RunScheduler(first, b, "first", log) }()
	waitScheduler(t, ctx, func() bool {
		var holder string
		return s.DB.Table("module_leases").Select("holder").Where("name=?", schedulerModule).Scan(&holder).Error == nil && holder == "first"
	})
	go func() { done <- s.RunScheduler(ctx, b, "second", log) }()
	defer func() { stopFirst(); cancel(); <-done; <-done }()
	if _, ok, err := s.AcquireModule(ctx, schedulerModule, "third"); err != nil || ok {
		t.Fatal("more than one active scheduler", ok, err)
	}
	stopFirst()
	waitScheduler(t, ctx, func() bool {
		var holder string
		return s.DB.Table("module_leases").Select("holder").Where("name=? AND lease_until>clock_timestamp()", schedulerModule).Scan(&holder).Error == nil && holder == "second"
	})
	task, err := s.Ensure(ctx, spec("after-takeover"), "test")
	if err != nil {
		t.Fatal(err)
	}
	waitScheduler(t, ctx, func() bool {
		var current Task
		if s.DB.First(&current, "id=?", task.ID).Error != nil || current.DispatchState != "confirmed" {
			return false
		}
		if current.Dispatches != 1 {
			t.Error("standby duplicated publication", current.Dispatches)
		}
		return true
	})
}

func TestCacheQueueMigrationRetainsLastConfirmedDispatch(t *testing.T) {
	ctx := context.Background()
	s := testStoreForProtocol(t, 3)
	down, err := os.ReadFile("../../control-migrations/000006_cache_queues.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("../../control-migrations/000006_cache_queues.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	taskSpec := spec("cache-queue-migration")
	taskSpec.Kind = "cache.version.publish"
	task, err := s.Ensure(ctx, taskSpec, "cache-migration")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Exec(string(down)).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Exec("UPDATE tasks SET dispatch_state='confirmed',dispatches=max_dispatches WHERE id=?", task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Exec(string(up)).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Recover(ctx, 10); err != nil {
		t.Fatal(err)
	}
	moved, ok, err := s.Reserve(ctx, CoreCacheQueue)
	if err != nil || !ok || moved.ID != task.ID || !moved.Deadline.Equal(task.Deadline) ||
		moved.DispatchGeneration <= task.DispatchGeneration || moved.Dispatches != task.MaxDispatches || moved.Attempts != task.Attempts {
		t.Fatal("cache queue migration lost identity, deadline or budget", moved, ok, err)
	}
	if _, ok, err := s.Claim(ctx, task.Notice()); err != nil || ok {
		t.Fatal("stale notice remained claimable", ok, err)
	}
	if _, ok, err := s.Claim(ctx, moved.Notice()); err != nil || !ok {
		t.Fatal("moved notice was not claimable", ok, err)
	}
}
