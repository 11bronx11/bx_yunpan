package aisystem

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	corepb "github.com/11bronx11/bx_yunpan/backend/internal/core/pb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func (q *Query) GetJob(ctx context.Context, r *pbv2.GetJobRequest) (*pbv2.GetJobResponse, error) {
	id, err := uuid.Parse(r.GetJobId())
	grant, grantErr := scopeBody(r.GetGrant())
	if err != nil || grantErr != nil || grant.Principal == uuid.Nil || q.Core == nil {
		return nil, status.Error(codes.NotFound, "job unavailable")
	}
	var j job
	err = q.DB.WithContext(ctx).Table("ai_published_jobs").Take(&j, "id=? AND owner_id=?", id, grant.Principal).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, status.Error(codes.NotFound, "job unavailable")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "ai.unavailable")
	}
	if j.FileID == nil {
		return nil, status.Error(codes.NotFound, "job unavailable")
	}
	files, err := q.Core.BatchGetFileRefs(ctx, &corepb.FileRefsRequest{Grant: r.GetGrant(), FileIds: []string{j.FileID.String()}})
	if err != nil {
		return nil, err
	}
	if len(files.GetFiles()) != 1 || files.Files[0].FileId != j.FileID.String() ||
		files.Files[0].ObjectId != j.ObjectID.String() || files.Files[0].ContentGeneration != j.ContentGeneration {
		return nil, status.Error(codes.NotFound, "job unavailable")
	}
	if _, err := q.Core.OpenRetrievalScope(ctx, &corepb.OpenScopeRequest{Grant: r.GetGrant()}); err != nil {
		return nil, err
	}
	out := &pbv2.GetJobResponse{Id: j.ID.String(), Status: j.Status, Progress: int32(j.Progress), TaskType: "ai.reprocess.v2"}
	if j.Status == "planning" {
		out.Status = "pending"
	}
	if j.ErrorCode != nil {
		out.ErrorCode = *j.ErrorCode
	}
	if j.ErrorMessage != nil {
		out.ErrorMessage = *j.ErrorMessage
	}
	out.RequestedTargets, err = decode[[]string](j.RequestedTargets)
	if err != nil {
		return nil, err
	}
	out.CapabilityOutcomes, err = decode[map[string]string](j.CapabilityOutcomes)
	if err != nil {
		return nil, err
	}
	out.ResultVersionRefs, err = decode[map[string]string](j.ResultVersionRefs)
	if err != nil {
		return nil, err
	}
	for target := range out.CapabilityOutcomes {
		if !wants(out.RequestedTargets, target) {
			delete(out.CapabilityOutcomes, target)
			delete(out.ResultVersionRefs, target)
		}
	}
	if j.SharedBuild && (j.Status == "succeeded" || j.Status == "partial_success" || j.Status == "failed") {
		out.Status = jobResultState(out.RequestedTargets, out.CapabilityOutcomes)
		if out.Status == "succeeded" {
			out.ErrorCode, out.ErrorMessage = "", ""
		} else if out.ErrorCode == "" {
			out.ErrorCode = "ai.reprocess_failed"
		}
	}
	return out, nil
}

type jobStage struct {
	TaskID          uuid.UUID
	Target, Outcome string
	Required        bool
	OutputID        *uuid.UUID
}

func ReconcileJobs(ctx context.Context, db *gorm.DB, control *asynccontrol.Store, limit int) error {
	if limit < 1 || limit > asynccontrol.MaxPlanNodes {
		return asynccontrol.ErrInvalid
	}
	var jobs []job
	if err := db.WithContext(ctx).Where("status IN ('pending','running','planning')").
		Order("updated_at,id").Limit(limit).Find(&jobs).Error; err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	tasks, err := control.ChainTasks(ctx, asynccontrol.EffectAI, ids)
	if err != nil {
		return err
	}
	byJob := make(map[uuid.UUID][]asynccontrol.ChainTask)
	for _, task := range tasks {
		byJob[task.ChainID] = append(byJob[task.ChainID], task)
	}
	for _, j := range jobs {
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := objectLock(tx, j.ObjectID, j.ContentGeneration); err != nil {
				return err
			}
			if err := tx.Take(&j, "id=?", j.ID).Error; err != nil {
				return err
			}
			if !slices.Contains([]string{"planning", "pending", "running"}, j.Status) {
				return nil
			}
			if j.Status == "planning" {
				saved, err := decode[savedPlan](j.PlanInput)
				if err != nil {
					return err
				}
				var o Object
				if err := tx.Take(&o, "object_id=? AND content_generation=?", j.ObjectID, j.ContentGeneration).Error; err != nil {
					return err
				}
				_, err = admitBuild(tx, &j, o, saved, false)
				return err
			}
			return reconcileJob(tx, &j, byJob[j.ID])
		}); err != nil {
			return err
		}
	}
	return nil
}

func reconcileJob(tx *gorm.DB, j *job, tasks []asynccontrol.ChainTask) error {
	if len(tasks) == 0 {
		saved, err := decode[savedPlan](j.PlanInput)
		if err != nil {
			return err
		}
		if saved.Deadline.Before(time.Now()) {
			return markJobFailed(tx, j, "ai.build.plan_not_received")
		}
		return tx.Model(j).Update("updated_at", gorm.Expr("clock_timestamp()")).Error
	}
	var stages []jobStage
	if err := tx.Table("ai_job_stages").Where("job_id=?", j.ID).Order("target,task_id").Find(&stages).Error; err != nil {
		return err
	}
	statuses := make(map[uuid.UUID]asynccontrol.ChainTask, len(tasks))
	for _, task := range tasks {
		statuses[task.ID] = task
	}
	results := make(map[string]string)
	refs := make(map[string]string)
	targets, err := decode[[]string](j.RequestedTargets)
	if err != nil {
		return err
	}
	saved, err := decode[savedPlan](j.PlanInput)
	if err != nil {
		return err
	}
	for target, id := range saved.ReusedVersions {
		results[target], refs[target] = asynccontrol.Succeeded, id
	}
	done := 0
	failureCode := ""
	for _, stage := range stages {
		task := statuses[stage.TaskID]
		if !asynccontrol.Terminal(task.State) {
			continue
		}
		outcome := stage.Outcome
		reason := task.FailureReason
		if outcome == "" || outcome == asynccontrol.NeedsAttention {
			outcome = task.Outcome
			if outcome == asynccontrol.Succeeded || outcome == asynccontrol.NeedsAttention || outcome == "" {
				outcome, reason = asynccontrol.NoResult, asynccontrol.NoResult
			}
			if err := tx.Table("ai_job_stages").Where("job_id=? AND task_id=? AND outcome=?", j.ID, stage.TaskID, stage.Outcome).
				Update("outcome", outcome).Error; err != nil {
				return err
			}
			if contentTask(task.Kind) {
				if err := markInterruptedCapability(tx, saved.Input, stage, buildFailureCode(reason, outcome)); err != nil {
					return err
				}
			}
		}
		done++
		results[stage.Target] = outcome
		delete(refs, stage.Target)
		if outcome == asynccontrol.Succeeded && stage.OutputID != nil && contentTask(task.Kind) {
			refs[stage.Target] = stage.OutputID.String()
		}
		if stage.Required && outcome != asynccontrol.Succeeded && reason != asynccontrol.PredecessorFailed &&
			(failureCode == "" || failureCode == "ai.build."+asynccontrol.NoResult) {
			failureCode = buildFailureCode(reason, outcome)
		}
	}
	state := "pending"
	progress := 0
	var errorCode any
	if done > 0 {
		state, progress = "running", min(99, done*100/len(stages))
	}
	if done == len(stages) && done > 0 {
		state, progress = jobResultState(targets, results), 100
		if state != "succeeded" {
			if failureCode == "" {
				failureCode = "ai.reprocess_failed"
			}
			errorCode = failureCode
		}
	}
	return tx.Model(j).Updates(map[string]any{"status": state, "progress": progress, "error_code": errorCode,
		"capability_outcomes": jsonValue(results), "result_version_refs": jsonValue(refs)}).Error
}

func jobResultState(targets []string, outcomes map[string]string) string {
	success := 0
	for _, target := range targets {
		if outcomes[target] == asynccontrol.Succeeded {
			success++
		}
	}
	if success == len(targets) {
		return "succeeded"
	}
	if success != 0 {
		return "partial_success"
	}
	return "failed"
}

func MaintainTaskPlans(ctx context.Context, db *gorm.DB, control *asynccontrol.Store, limit int, retention time.Duration) error {
	var position asynccontrol.Position
	err := control.DB.WithContext(ctx).Raw("SELECT last_xid::text AS last_x_id,last_seq FROM relay_positions WHERE source='ai-task-primary'").Scan(&position).Error
	if err != nil || position.LastXID == "" {
		return err
	}
	if _, err := strconv.ParseUint(position.LastXID, 10, 64); err != nil {
		return err
	}
	return db.WithContext(ctx).Exec(`DELETE FROM ai_task_outbox WHERE id IN (
 SELECT id FROM ai_task_outbox WHERE (event_xid,seq)<=(?::xid8,?)
 AND created_at<clock_timestamp()-(?*interval '1 millisecond') ORDER BY event_xid,seq LIMIT ?)`,
		position.LastXID, position.LastSeq, retention.Milliseconds(), limit).Error
}

func buildFailureCode(reason, outcome string) string {
	if reason == "" {
		reason = outcome
	}
	if strings.HasPrefix(reason, "ai.") {
		return reason
	}
	return "ai.build." + reason
}

func markInterruptedCapability(tx *gorm.DB, in aiprotocol.Input, stage jobStage, errorCode string) error {
	cap := stage.Target
	if cap == "vectors" {
		cap = "vector"
	}
	// A newer request changes source_task_id. Keep its state and existing
	// compatible publication even when this plan is skipped or unknown.
	return tx.Table("ai_capability_status").Where("object_id=? AND content_generation=? AND capability=? AND source_task_id=? AND latest_build_state='pending'",
		in.Intent.ObjectID, in.Intent.ContentGeneration, cap, stage.TaskID).
		Updates(map[string]any{"latest_build_state": "failed", "error_code": errorCode, "observed_at": gorm.Expr("clock_timestamp()")}).Error
}
