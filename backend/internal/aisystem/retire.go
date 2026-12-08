package aisystem

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func (c *Command) RetireObject(ctx context.Context, r *pbv2.RetireObjectRequest) (*pbv2.RetireObjectResponse, error) {
	eventID, e1 := uuid.Parse(r.GetEventId())
	objectID, e2 := uuid.Parse(r.GetObjectId())
	tomb := aiprotocol.Tombstone{ObjectID: objectID, ContentGeneration: r.GetContentGeneration(), LifecycleRevision: r.GetLifecycleRevision()}
	if e1 != nil || e2 != nil || eventID == uuid.Nil || tomb.Validate() != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid retirement")
	}
	digest := aiprotocol.HashJSON(tomb)
	result := &pbv2.RetireObjectResponse{}
	err := c.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := dblock.Transaction(tx, "retire-event:"+eventID.String()); err != nil {
			return err
		}
		var previous struct{ InputDigest, Disposition string }
		q := tx.Table("ai_retire_receipts").Where("event_id=?", eventID).Find(&previous)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 0 {
			if previous.InputDigest != digest {
				return status.Error(codes.AlreadyExists, "retirement identity conflict")
			}
			result.Disposition = previous.Disposition
			return nil
		}
		if err := objectLock(tx, objectID, tomb.ContentGeneration); err != nil {
			return err
		}
		var object Object
		err := tx.Take(&object, "object_id=? AND content_generation=?", objectID, tomb.ContentGeneration).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			object = Object{ObjectID: objectID, ContentGeneration: tomb.ContentGeneration}
			if err := tx.Exec(`INSERT INTO ai_objects(object_id,content_generation,content_hash,size,media_type,profile_id,profile_revision)
 VALUES(?,?, '',0,'','','')`, objectID, tomb.ContentGeneration).Error; err != nil {
				return err
			}
		case err != nil:
			return err
		}
		i := aiprotocol.Intent{ObjectID: objectID, ContentGeneration: tomb.ContentGeneration, LifecycleRevision: tomb.LifecycleRevision,
			ContentHash: object.ContentHash, Size: object.Size}
		switch {
		case object.LifecycleRevision > tomb.LifecycleRevision:
			result.Disposition = "superseded"
		case object.TombstonedAt != nil:
			if err := tx.Model(&Object{}).Where("object_id=? AND content_generation=?", objectID, tomb.ContentGeneration).
				Update("lifecycle_revision", gorm.Expr("GREATEST(lifecycle_revision,?)", tomb.LifecycleRevision)).Error; err != nil {
				return err
			}
			result.Disposition = "already_retired"
		default:
			if err := retireObject(tx, i); err != nil {
				return err
			}
			if err := c.retirementPlan(tx, eventID, i); err != nil {
				return err
			}
			result.Disposition = "retired"
		}
		return tx.Exec(`INSERT INTO ai_retire_receipts(event_id,input_digest,disposition,object_id,content_generation,lifecycle_revision)
 VALUES(?,?,?,?,?,?)`, eventID, digest, result.Disposition, objectID, tomb.ContentGeneration, tomb.LifecycleRevision).Error
	})
	return result, err
}

func retireObject(tx *gorm.DB, i aiprotocol.Intent) error {
	for _, table := range []string{"ai_sources", "ai_content_versions", "ai_embedding_sets", "ai_summaries"} {
		if err := tx.Table(table).Where("object_id=? AND content_generation=?", i.ObjectID, i.ContentGeneration).
			Update("retired_at", gorm.Expr("COALESCE(retired_at,clock_timestamp())")).Error; err != nil {
			return err
		}
	}
	return tx.Model(&Object{}).Where("object_id=? AND content_generation=?", i.ObjectID, i.ContentGeneration).
		Updates(map[string]any{"tombstoned_at": gorm.Expr("COALESCE(tombstoned_at,clock_timestamp())"),
			"lifecycle_revision": gorm.Expr("GREATEST(lifecycle_revision,?)", i.LifecycleRevision),
			"active_source_id":   nil, "active_content_version_id": nil, "active_embedding_set_id": nil, "active_summary_id": nil}).Error
}

func (c *Command) retirementPlan(tx *gorm.DB, eventID uuid.UUID, i aiprotocol.Intent) error {
	now := time.Now().UTC()
	if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
		return err
	}
	now = now.UTC()
	// External deletes can run immediately. Old writes that return late remain
	// covered by the delayed retirement sweep and pre-write orphan records.
	plan := asynccontrol.TaskPlan{ID: uuid.NewSHA1(eventID, []byte("ai-retire")), Version: 1, Deadline: now.Add(c.TaskLifetime)}
	backends, err := retirementBackends(tx, i)
	if err != nil {
		return err
	}
	for _, backend := range backends {
		kind := textProjectionKind
		if backend == "qd" {
			kind = vectorProjectionKind
		}
		in := aiprotocol.Input{Intent: i, Operation: "delete"}
		sp := spec(kind, in)
		plan.Nodes = append(plan.Nodes, asynccontrol.PlanNode{Key: stageKey(kind), Kind: kind, ResourceKey: sp.ResourceKey, ShardKey: sp.ShardKey, Input: sp.Input})
	}
	if len(plan.Nodes) > 0 {
		if err := addPlan(tx, plan); err != nil {
			return err
		}
	}
	return addArtifactSweep(tx, artifactSweepOrigin(i, true), i, now.UTC().Truncate(24*time.Hour).Add(9*24*time.Hour), c.TaskLifetime, backends, "delete")
}

func addArtifactSweep(tx *gorm.DB, origin uuid.UUID, i aiprotocol.Intent, due time.Time, lifetime time.Duration, backends []string, operation string) error {
	id := uuid.NewSHA1(origin, []byte("ai-artifact-sweep:"+due.UTC().Format("2006-01-02")))
	plan := asynccontrol.TaskPlan{ID: id, Version: 1, Deadline: due.Add(lifetime)}
	in := aiprotocol.Input{Intent: aiprotocol.Intent{ObjectID: i.ObjectID, ContentGeneration: i.ContentGeneration, ContentHash: i.ContentHash, Size: i.Size},
		Operation: "retire", MaintenanceAt: due.Unix()}
	for _, backend := range backends {
		kind := textProjectionKind
		if backend == "qd" {
			kind = vectorProjectionKind
		}
		projectInput := in
		projectInput.Operation = operation
		sp := spec(kind, projectInput)
		key := stageKey(kind)
		plan.Nodes = append(plan.Nodes, asynccontrol.PlanNode{Key: key, Kind: kind, ResourceKey: sp.ResourceKey, ShardKey: sp.ShardKey, Input: sp.Input, NotBefore: due})
	}
	sp := spec("ai.artifact.gc", in)
	plan.Nodes = append(plan.Nodes, asynccontrol.PlanNode{Key: "artifact.gc", Kind: sp.Kind, ResourceKey: sp.ResourceKey, ShardKey: sp.ShardKey, Input: sp.Input, NotBefore: due})
	return addPlan(tx, plan)
}

func retirementBackends(tx *gorm.DB, i aiprotocol.Intent) ([]string, error) {
	var backends []string
	err := tx.Raw(`SELECT backend FROM ai_projection_states WHERE object_id=? AND content_generation=? AND operation='upsert'
 UNION SELECT backend FROM ai_orphan_projections WHERE object_id=? AND content_generation=?
 ORDER BY backend`, i.ObjectID, i.ContentGeneration, i.ObjectID, i.ContentGeneration).Scan(&backends).Error
	return backends, err
}

func artifactSweepOrigin(i aiprotocol.Intent, retired bool) uuid.UUID {
	return uuid.NewSHA1(i.ObjectID, []byte(fmt.Sprintf("ai-maintenance:%d:%t", i.ContentGeneration, retired)))
}
