package asynccontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type Event struct {
	AggregateVersion *int64
	ID, AggregateID  uuid.UUID
	EventType        string
	Payload          datatypes.JSON
	TaskPlan         datatypes.JSON
	TraceContext     datatypes.JSON
	XID              string `gorm:"column:event_xid"`
	Seq              int64
	CreatedAt        time.Time
}
type Position struct {
	Source, LastXID  string
	LastSeq, Version int64
	UpdatedAt        time.Time
}
type Relay struct {
	Control     *Store
	Business    *gorm.DB
	Source      string
	SourceTable string
	PlanDomain  string
	ModuleName  string
	Rows, Bytes int
}

// LegacyRelay is used by the offline importer with the original schema.
type LegacyRelay struct {
	Relay
	Plan   func(context.Context, Event) ([]Spec, error)
	Accept func(*gorm.DB, Task, Event, Spec) error
}

const SubscriptionPlanVersion = 1

func (r *Relay) module() string {
	if r.ModuleName != "" {
		return r.ModuleName
	}
	return "relay"
}
func (r *Relay) Read(ctx context.Context, p Position) ([]Event, error) {
	return r.read(ctx, p, false)
}

func (r *Relay) sourceTable() string {
	if r.SourceTable != "" {
		return r.SourceTable
	}
	return "outbox_events"
}

func (r *Relay) read(ctx context.Context, p Position, legacy bool) ([]Event, error) {
	table := r.sourceTable()
	var plan string
	switch table {
	case "outbox_events":
		if !legacy {
			plan = ",task_plan"
		}
	case "ai_task_outbox":
	default:
		return nil, ErrInvalid
	}
	var events []Event
	err := r.Business.WithContext(ctx).Raw(`SELECT id,aggregate_id,event_type,payload,trace_context,event_xid::text,seq,created_at,aggregate_version`+plan+`
 FROM `+table+`
 WHERE event_xid < pg_snapshot_xmin(pg_current_snapshot())
 AND (event_xid,seq) > (?::xid8,?) ORDER BY event_xid,seq LIMIT ?`, p.LastXID, p.LastSeq, r.Rows).Scan(&events).Error
	if err != nil {
		return nil, err
	}
	n := 0
	total := 0
	for i := range events {
		e := &events[i]
		if table == "ai_task_outbox" {
			e.TaskPlan = e.Payload
		}
		size := len(e.Payload) + len(e.TaskPlan)
		if table == "ai_task_outbox" {
			size = len(e.Payload)
		}
		if n > 0 && total+size > r.Bytes {
			break
		}
		total += size
		n++
	}
	return events[:n], nil
}

func (r *Relay) Step(ctx context.Context, token uuid.UUID) (int, error) {
	if r.PlanDomain != EffectCore && r.PlanDomain != EffectAI {
		return 0, ErrInvalid
	}
	return r.step(ctx, token, nil)
}

func (r *LegacyRelay) Step(ctx context.Context, token uuid.UUID) (int, error) {
	if r.Control.ProtocolVersion != 2 || r.Plan == nil {
		return 0, ErrInvalid
	}
	return r.Relay.step(ctx, token, r)
}

func (r *Relay) step(ctx context.Context, token uuid.UUID, legacy *LegacyRelay) (int, error) {
	if r.Rows <= 0 || r.Bytes <= 0 {
		return 0, ErrInvalid
	}
	if err := r.Control.DB.WithContext(ctx).Exec("INSERT INTO relay_positions(source) VALUES(?) ON CONFLICT DO NOTHING", r.Source).Error; err != nil {
		return 0, err
	}
	var p Position
	if err := r.Control.DB.WithContext(ctx).Raw("SELECT source,last_xid::text AS last_x_id,last_seq,version,updated_at FROM relay_positions WHERE source=?", r.Source).Scan(&p).Error; err != nil {
		return 0, err
	}
	events, err := r.read(ctx, p, legacy != nil)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	// Bound snapshots and business reads. No business locks or remote calls while
	// holding control locks; a failed plan is durably isolated instead of skipped.
	type planned struct {
		event      Event
		specs      []Spec
		plan       *TaskPlan
		planDigest string
		reason     string
		digest     string
	}
	plans := make([]planned, 0, len(events))
	for _, e := range events {
		identity, _ := json.Marshal(struct {
			Type      string
			Aggregate uuid.UUID
			Payload   json.RawMessage
		}{e.EventType, e.AggregateID, json.RawMessage(e.Payload)})
		digest, _, digestErr := Digest(identity)
		var specs []Spec
		var planErr error
		var plan *TaskPlan
		var planDigest string
		switch {
		case digestErr != nil:
			planErr = digestErr
		case len(e.Payload) > r.Bytes || len(e.TaskPlan) > r.Bytes:
			planErr = fmt.Errorf("event exceeds maximum payload: %d", max(len(e.Payload), len(e.TaskPlan)))
		case legacy != nil:
			specs, planErr = legacy.Plan(ctx, e)
			if planErr != nil && !errors.Is(planErr, ErrInvalid) {
				return 0, planErr
			}
		case len(e.TaskPlan) != 0:
			var decoded TaskPlan
			decoded, planDigest, planErr = r.Control.Registry.parsePlan(e.TaskPlan, r.PlanDomain)
			if planErr == nil {
				plan = &decoded
			}
		case e.EventType == TaskPlanEvent:
			planErr = ErrInvalid
		}
		reason := ""
		if planErr != nil {
			reason = planErr.Error()
		}
		plans = append(plans, planned{e, specs, plan, planDigest, reason, digest})
	}
	err = r.Control.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var live int64
		if err := tx.Raw("SELECT count(*) FROM module_leases WHERE name=? AND token=? AND lease_until>clock_timestamp()", r.module(), token).Scan(&live).Error; err != nil {
			return err
		}
		if live != 1 {
			return ErrLost
		}
		var current Position
		if err := tx.Raw("SELECT source,last_xid::text AS last_x_id,last_seq,version FROM relay_positions WHERE source=? FOR UPDATE", r.Source).Scan(&current).Error; err != nil {
			return err
		}
		if current.Version != p.Version || current.LastXID != p.LastXID || current.LastSeq != p.LastSeq {
			return ErrLost
		}
		for _, item := range plans {
			e := item.event
			var existing struct{ InputDigest string }
			q := tx.Table("event_inbox").Select("input_digest").Where("id=?", e.ID).Scan(&existing)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected > 0 {
				if existing.InputDigest != item.digest {
					if err := r.Control.quarantine(tx, "event:"+e.ID.String(), nil, "event identity input conflict", e.Payload); err != nil {
						return err
					}
				}
				continue
			}
			plan, _ := json.Marshal(item.specs)
			if item.plan != nil {
				plan = e.TaskPlan
			}
			status := "accepted"
			if item.reason != "" {
				status = Quarantined
			}
			if err := tx.Exec(`INSERT INTO event_inbox(id,event_type,aggregate_id,input_digest,payload,plan,status,reason,source_xid,source_seq,plan_version)
    VALUES(?,?,?,?,?::jsonb,?::jsonb,?,?,?::xid8,?,?)`, e.ID, e.EventType, e.AggregateID, item.digest, string(e.Payload), string(plan), status, item.reason, e.XID, e.Seq, SubscriptionPlanVersion).Error; err != nil {
				return err
			}
			if item.reason != "" {
				if err := r.Control.quarantine(tx, "event:"+e.ID.String(), nil, item.reason, e.Payload); err != nil {
					return err
				}
				continue
			}
			if item.plan != nil {
				err := r.Control.acceptPlan(tx, *item.plan, r.PlanDomain, item.planDigest, e)
				if errors.Is(err, ErrConflict) {
					const reason = "task plan identity input conflict"
					if err := tx.Table("event_inbox").Where("id=?", e.ID).Updates(map[string]any{"status": Quarantined, "reason": reason}).Error; err != nil {
						return err
					}
					if err := r.Control.quarantine(tx, "event:"+e.ID.String(), nil, reason, nil); err != nil {
						return err
					}
				} else if err != nil {
					return err
				}
				continue
			}
			// Only the offline importer supplies legacy specifications.
			for _, spec := range item.specs {
				if len(spec.Trace) == 0 {
					spec.Trace = json.RawMessage(e.TraceContext)
				}
				task, err := r.Control.ensure(tx, spec, "event:"+e.ID.String())
				if err != nil {
					return err
				}
				digest, _, digestErr := Digest(spec.Input)
				if digestErr != nil {
					return digestErr
				}
				if task.InputDigest != digest || task.Kind != spec.Kind || task.ShardKey != spec.ShardKey {
					if err := tx.Table("event_inbox").Where("id=?", e.ID).Updates(map[string]any{"status": Quarantined, "reason": "semantic input conflict"}).Error; err != nil {
						return err
					}
					continue
				}
				if legacy.Accept != nil {
					if err := legacy.Accept(tx, task, e, spec); err != nil {
						return err
					}
				}
			}
		}
		last := events[len(events)-1]
		return owned(tx.Exec(`UPDATE relay_positions SET last_xid=?::xid8,last_seq=?,version=version+1,updated_at=clock_timestamp()
   WHERE source=? AND version=? AND EXISTS(SELECT 1 FROM module_leases WHERE name=? AND token=? AND lease_until>clock_timestamp())`, last.XID, last.Seq, r.Source, p.Version, r.module(), token))
	})
	return len(events), err
}
