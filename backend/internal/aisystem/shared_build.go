package aisystem

import (
	"slices"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const rebuildCooldown = time.Minute

// admitBuild runs under the object lock, both on submission and after waiting.
func admitBuild(tx *gorm.DB, j *job, o Object, saved savedPlan, newJob bool) (*pbv2.Acceptance, error) {
	var now time.Time
	if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
		return nil, err
	}
	replayed := false
	save := func() error {
		j.PlanInput = jsonValue(saved)
		if newJob {
			if j.OwnerID != nil {
				return tx.Create(j).Error
			}
			q := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(j)
			if q.Error != nil || q.RowsAffected != 0 {
				return q.Error
			}
			replayed = true
			return tx.Take(j, "id=?", j.ID).Error
		}
		return tx.Model(j).Updates(map[string]any{"plan_input": j.PlanInput, "build_job_id": j.BuildJobID,
			"status": j.Status, "progress": j.Progress, "capability_outcomes": j.CapabilityOutcomes,
			"result_version_refs": j.ResultVersionRefs, "error_code": j.ErrorCode}).Error
	}
	accepted := func(disposition string) (*pbv2.Acceptance, error) {
		if err := save(); err != nil {
			return nil, err
		}
		if j.OwnerID != nil {
			return manualAcceptance(*j, disposition), nil
		}
		if replayed {
			disposition = "existing_job"
		}
		return acceptance(*j, disposition), nil
	}
	if o.TombstonedAt != nil || !saved.Deadline.After(now) {
		code := "ai.build.authorization_expired"
		if o.TombstonedAt != nil {
			code = "ai.build.retired"
		}
		j.Status, j.Progress, j.ErrorCode = "failed", 100, &code
		return accepted("accepted")
	}

	in := saved.Input
	var active []job
	if err := tx.Where("object_id=? AND content_generation=? AND status IN ('pending','running')",
		o.ObjectID, o.ContentGeneration).Order("created_at DESC,id").Find(&active).Error; err != nil {
		return nil, err
	}
	for _, build := range active {
		covers, err := buildCovers(tx, build, in)
		if err != nil {
			return nil, err
		}
		if !covers {
			continue
		}
		if j.OwnerID == nil && newJob {
			return acceptance(build, "existing_job"), nil
		}
		j.BuildJobID, j.Status = &build.ID, "joined"
		return accepted("existing_job")
	}
	if len(active) != 0 {
		saved.FillMissing = true
		return accepted("accepted")
	}

	versions, err := publishedBuild(tx, o, in)
	if err != nil {
		return nil, err
	}
	var missing []string
	var latest time.Time
	refs := make(map[string]string)
	for _, target := range in.Intent.Targets {
		version, ok := versions[target]
		if !ok {
			missing = append(missing, target)
			continue
		}
		refs[target] = version.ID.String()
		if latest.Before(version.PublishedAt) {
			latest = version.PublishedAt
		}
	}
	recent := false
	if j.OwnerID != nil && !saved.FillMissing {
		recent, err = recentBuild(tx, o, now, latest)
		if err != nil {
			return nil, err
		}
	}
	if len(missing) == 0 && (j.OwnerID == nil || saved.FillMissing || recent) {
		if j.OwnerID == nil && newJob {
			return &pbv2.Acceptance{Disposition: "existing_result"}, nil
		}
		j.Status, j.Progress = "succeeded", 100
		outcomes := make(map[string]string, len(refs))
		for target := range refs {
			outcomes[target] = asynccontrol.Succeeded
		}
		j.CapabilityOutcomes, j.ResultVersionRefs = jsonValue(outcomes), jsonValue(refs)
		return accepted("existing_result")
	}
	if saved.FillMissing || j.OwnerID == nil || recent {
		in.Intent.Targets = missing
		saved.ReusedVersions = refs
	}
	if err := save(); err != nil {
		return nil, err
	}
	if replayed {
		return acceptance(*j, "existing_job"), nil
	}
	if err := planJob(tx, j, o, in, saved.Deadline, now, versions); err != nil {
		return nil, err
	}
	if j.OwnerID != nil {
		return manualAcceptance(*j, "accepted"), nil
	}
	return acceptance(*j, "accepted"), nil
}

func recentBuild(tx *gorm.DB, o Object, now, latest time.Time) (bool, error) {
	var build struct {
		Status      string
		PublishedAt *time.Time
	}
	q := tx.Table("ai_jobs j").Select(`j.status,(SELECT max(r.committed_at) FROM ai_job_stages s
 JOIN ai_commit_receipts r ON r.task_id=s.task_id
 WHERE s.job_id=j.id AND r.object_id=j.object_id AND r.content_generation=j.content_generation AND r.outcome='succeeded') AS published_at`).
		Where(`j.object_id=? AND j.content_generation=? AND j.status IN ('succeeded','partial_success','failed')
 AND EXISTS (SELECT 1 FROM ai_job_stages WHERE job_id=j.id)`, o.ObjectID, o.ContentGeneration).
		Order("j.updated_at DESC,j.id").Limit(1).Find(&build)
	if q.Error != nil {
		return false, q.Error
	}
	if q.RowsAffected == 0 {
		return latest.After(now.Add(-rebuildCooldown)), nil
	}
	return build.Status == "succeeded" && build.PublishedAt != nil && build.PublishedAt.After(now.Add(-rebuildCooldown)), nil
}

func buildCovers(tx *gorm.DB, build job, in aiprotocol.Input) (bool, error) {
	saved, err := decode[savedPlan](build.PlanInput)
	if err != nil {
		return false, err
	}
	prior := saved.Input
	if prior.Profile != in.Profile {
		return false, nil
	}
	var targets []string
	if err := tx.Table("ai_job_stages").Where("job_id=?", build.ID).Pluck("target", &targets).Error; err != nil {
		return false, err
	}
	for _, target := range in.Intent.Targets {
		switch target {
		case "projection_text":
			if prior.TextTargetEpoch != in.TextTargetEpoch || prior.TargetNamespace != in.TargetNamespace {
				return false, nil
			}
		case "projection_vector":
			if prior.VectorTargetEpoch != in.VectorTargetEpoch || prior.TargetNamespace != in.TargetNamespace {
				return false, nil
			}
		}
		if !slices.Contains(targets, target) && saved.ReusedVersions[target] == "" {
			return false, nil
		}
	}
	return true, nil
}

type buildVersion struct {
	ID          uuid.UUID
	PublishedAt time.Time
}

func publishedBuild(tx *gorm.DB, o Object, in aiprotocol.Input) (map[string]buildVersion, error) {
	versions := make(map[string]buildVersion)
	profile := in.Profile
	if o.ActiveSourceID == nil {
		return versions, nil
	}
	source := tx.Table("ai_sources").Where("id=? AND object_id=? AND content_generation=? AND retired_at IS NULL",
		o.ActiveSourceID, o.ObjectID, o.ContentGeneration)
	if aiprotocol.VisionImage(o.MediaType) {
		source = source.Where("vision_model_version=?", profile.VisionModel)
	} else {
		source = source.Where("parser_profile_version=?", profile.Parser)
	}
	load := func(target string, q *gorm.DB) error {
		var version buildVersion
		if err := q.Select("id,published_at").Find(&version).Error; err != nil {
			return err
		}
		if version.ID != uuid.Nil {
			versions[target] = version
		}
		return nil
	}
	if err := load("source", source); err != nil || versions["source"].ID == uuid.Nil {
		return versions, err
	}
	if o.ActiveContentVersionID != nil {
		if err := load("text", tx.Table("ai_content_versions").
			Where("id=? AND source_id=? AND chunker_version=? AND retired_at IS NULL",
				o.ActiveContentVersionID, o.ActiveSourceID, profile.Chunker)); err != nil {
			return nil, err
		}
	}
	if profile.EnableVectors && o.ActiveEmbeddingSetID != nil && versions["text"].ID != uuid.Nil {
		if err := load("vectors", tx.Table("ai_embedding_sets").
			Where("id=? AND content_version_id=? AND provider=? AND model=? AND revision=? AND dimension=? AND retired_at IS NULL",
				o.ActiveEmbeddingSetID, o.ActiveContentVersionID, profile.EmbeddingProvider, profile.EmbeddingModel, profile.EmbeddingRevision, profile.Dimension)); err != nil {
			return nil, err
		}
	}
	if profile.EnableSummary && o.ActiveSummaryID != nil {
		if err := load("summary", tx.Table("ai_summaries").
			Where("id=? AND source_id=? AND provider=? AND chat_model=? AND revision=? AND prompt_version=? AND retired_at IS NULL",
				o.ActiveSummaryID, o.ActiveSourceID, profile.SummaryProvider, profile.SummaryModel, profile.SummaryRevision, profile.Prompt)); err != nil {
			return nil, err
		}
	}
	for _, projection := range []struct {
		target, backend, inputTarget string
		epoch                        int64
	}{
		{"projection_text", "es", "text", in.TextTargetEpoch},
		{"projection_vector", "qd", "vectors", in.VectorTargetEpoch},
	} {
		if !wants(in.Intent.Targets, projection.target) || versions[projection.inputTarget].ID == uuid.Nil {
			continue
		}
		in.TargetEpoch = projection.epoch
		id, _, _, err := projectionIdentity(projection.backend, in)
		if err != nil {
			return nil, err
		}
		completed := tx.Table("ai_projection_states").Select("artifact_version_id AS id,published_at").
			Where("target_id=? AND artifact_version_id=? AND operation='upsert' AND state='complete' AND published_at IS NOT NULL",
				id, versions[projection.inputTarget].ID)
		if err := load(projection.target, tx.Table("(?) AS projection", completed)); err != nil {
			return nil, err
		}
	}
	return versions, nil
}
