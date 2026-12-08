package aisystem

import (
	"encoding/json"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"go.opentelemetry.io/otel"
	"slices"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"gorm.io/gorm"
)

type savedPlan struct {
	Input    aiprotocol.Input
	Deadline time.Time
}

const (
	sourceKind           = "ai.source.prepare"
	textKind             = "ai.text.build"
	vectorKind           = "ai.embedding.generate"
	summaryKind          = "ai.summary.generate"
	textProjectionKind   = "ai.project.text"
	vectorProjectionKind = "ai.project.vector"
)

func planJob(tx *gorm.DB, j *job, object Object, in aiprotocol.Input, deadline time.Time) error {
	var now time.Time
	if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
		return err
	}
	if object.TombstonedAt != nil || !deadline.After(now) {
		code := "ai.build.authorization_expired"
		if object.TombstonedAt != nil {
			code = "ai.build.retired"
		}
		return tx.Model(j).Updates(map[string]any{"status": "failed", "progress": 100, "error_code": code}).Error
	}
	i := in.Intent
	targets := i.Targets
	plan := asynccontrol.TaskPlan{ID: j.ID, Version: 1, Deadline: deadline}
	projection := len(in.ProjectionBackends) == 0 || slices.Contains(in.ProjectionBackends, "es_qdrant")
	explicitTextProjection, explicitVectorProjection := wants(targets, "projection_text"), wants(targets, "projection_vector")
	if !projection && (explicitTextProjection || explicitVectorProjection) {
		return markJobFailed(tx, j, "ai.capability_disabled")
	}
	// Freeze reusable inputs. Prefer the active source for targeted rebuilds.
	// If a necessary input is already being built, keep this request in AI PG
	// until the running plan publishes or stops.
	i.Seqs = aiprotocol.Seqs{Source: object.DesiredSourceSeq, Text: object.DesiredTextSeq, Vector: object.DesiredVectorSeq, Summary: object.DesiredSummarySeq}
	buildSource := wants(targets, "source") || object.ActiveSourceID == nil
	if !buildSource {
		compatible, err := sourceCompatible(tx, object, in.Profile)
		if err != nil {
			return err
		}
		buildSource = !compatible
	}
	buildText := buildSource || wants(targets, "text") ||
		(object.ActiveContentVersionID == nil && (wants(targets, "vectors") || explicitTextProjection || explicitVectorProjection))
	buildVector := in.Profile.EnableVectors && (buildText || wants(targets, "vectors") || (explicitVectorProjection && object.ActiveEmbeddingSetID == nil))
	buildSummary := in.Profile.EnableSummary && (buildSource || wants(targets, "summary"))
	if !wants(targets, "source") && (object.ActiveSourceID == nil ||
		buildSource && object.ActiveSourceID != nil || object.ActiveContentVersionID == nil && buildText ||
		object.ActiveEmbeddingSetID == nil && explicitVectorProjection) {
		var pending int64
		if err := tx.Model(&job{}).Where("id<>? AND object_id=? AND content_generation=? AND status IN ('pending','running')", j.ID, j.ObjectID, j.ContentGeneration).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			return nil
		}
	}
	if buildSource {
		i.Seqs.Source++
	} else {
		in.SourceID = *object.ActiveSourceID
	}
	if buildText {
		i.Seqs.Text++
	} else if object.ActiveContentVersionID != nil {
		in.ContentVersionID = *object.ActiveContentVersionID
	}
	if buildVector {
		i.Seqs.Vector++
	} else if object.ActiveEmbeddingSetID != nil {
		in.EmbeddingSetID = *object.ActiveEmbeddingSetID
	}
	if buildSummary {
		i.Seqs.Summary++
	}
	in.Intent = i
	add := func(kind, target string, required bool, epoch int64, predecessors ...string) error {
		input := in
		input.TargetEpoch = epoch
		var deps aiprotocol.BuildDependencies
		var requires []string
		for _, predecessor := range predecessors {
			if predecessor == "" {
				continue
			}
			key := stageKey(predecessor)
			requires = append(requires, key)
			id := asynccontrol.PlanTaskID(plan.ID, key)
			switch predecessor {
			case sourceKind:
				deps.Source = &id
			case textKind:
				deps.Text = &id
			case vectorKind:
				deps.Vector = &id
			}
		}
		if len(requires) > 0 {
			input.Dependencies = &deps
		}
		sp := spec(kind, input)
		key := stageKey(kind)
		plan.Nodes = append(plan.Nodes, asynccontrol.PlanNode{Key: key, Kind: kind, OwnerKey: sp.OwnerKey,
			ResourceKey: sp.ResourceKey, ShardKey: sp.ShardKey, Input: sp.Input, Requires: requires})
		if err := tx.Exec("INSERT INTO ai_job_stages(job_id,task_id,target,required) VALUES(?,?,?,?)", j.ID, asynccontrol.PlanTaskID(plan.ID, key), target, required).Error; err != nil {
			return err
		}
		if contentTask(kind) {
			cap := target
			if cap == "vectors" {
				cap = "vector"
			}
			return capability(tx, i, cap, seq(input, cap), "pending", "", asynccontrol.PlanTaskID(plan.ID, key))
		}
		return nil
	}
	var source, text, vector string
	if buildSource {
		source = sourceKind
		if err := add(source, "source", true, in.TargetEpoch); err != nil {
			return err
		}
	}
	if buildText {
		text = textKind
		if err := add(text, "text", true, in.TargetEpoch, source); err != nil {
			return err
		}
	}
	if buildVector {
		vector = vectorKind
		if err := add(vector, "vectors", wants(targets, "vectors") || explicitVectorProjection, in.TargetEpoch, text); err != nil {
			return err
		}
	}
	if buildSummary {
		if err := add(summaryKind, "summary", wants(targets, "summary"), in.TargetEpoch, source); err != nil {
			return err
		}
	}
	if projection && (buildText || explicitTextProjection) {
		if err := add(textProjectionKind, "projection_text", explicitTextProjection, in.TextTargetEpoch, text); err != nil {
			return err
		}
	}
	if projection && (buildVector || explicitVectorProjection) {
		if err := add(vectorProjectionKind, "projection_vector", explicitVectorProjection, in.VectorTargetEpoch, text, vector); err != nil {
			return err
		}
	}
	if len(plan.Nodes) == 0 {
		return markJobFailed(tx, j, "ai.capability_disabled")
	}
	if err := tx.Model(&Object{}).Where("object_id=? AND content_generation=?", j.ObjectID, j.ContentGeneration).
		Updates(map[string]any{"desired_source_seq": i.Seqs.Source, "desired_text_seq": i.Seqs.Text, "desired_vector_seq": i.Seqs.Vector,
			"desired_summary_seq": i.Seqs.Summary, "profile_id": in.Profile.ID, "profile_revision": in.Profile.Revision,
			"lifecycle_revision": gorm.Expr("GREATEST(lifecycle_revision,?)", i.LifecycleRevision), "updated_at": now}).Error; err != nil {
		return err
	}
	if err := addPlan(tx, plan); err != nil {
		return err
	}
	due := now.UTC().Truncate(24 * time.Hour).Add(9 * 24 * time.Hour)
	maintenance := artifactSweepOrigin(i, false)
	backends, err := retirementBackends(tx, i)
	if err != nil {
		return err
	}
	lifetime := deadline.Sub(time.Unix(in.Intent.RequestedAt, 0))
	if err := addArtifactSweep(tx, maintenance, i, due, lifetime, backends, "retire"); err != nil {
		return err
	}
	return tx.Model(j).Update("status", "pending").Error
}

func addPlan(tx *gorm.DB, plan asynccontrol.TaskPlan) error {
	body, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	carrier := outbox.TraceCarrier{}
	otel.GetTextMapPropagator().Inject(tx.Statement.Context, carrier)
	trace, err := json.Marshal(carrier)
	if err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO ai_task_outbox(id,aggregate_id,event_type,payload,trace_context) VALUES(?,?,?,?::jsonb,?::jsonb) ON CONFLICT(id) DO NOTHING`,
		plan.ID, plan.ID, asynccontrol.TaskPlanEvent, string(body), string(trace)).Error
}

func markJobFailed(tx *gorm.DB, j *job, code string) error {
	return tx.Model(j).Updates(map[string]any{"status": "failed", "progress": 100, "error_code": code}).Error
}

func sourceCompatible(tx *gorm.DB, o Object, profile aiprotocol.Profile) (bool, error) {
	if o.ActiveSourceID == nil {
		return false, nil
	}
	q := tx.Table("ai_sources").Where("id=? AND object_id=? AND content_generation=? AND retired_at IS NULL",
		*o.ActiveSourceID, o.ObjectID, o.ContentGeneration)
	if aiprotocol.VisionImage(o.MediaType) {
		q = q.Where("vision_model_version=?", profile.VisionModel)
	} else {
		q = q.Where("parser_profile_version=?", profile.Parser)
	}
	var count int64
	err := q.Count(&count).Error
	return count == 1, err
}
