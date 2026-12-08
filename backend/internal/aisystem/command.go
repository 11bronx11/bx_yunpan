package aisystem

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type Command struct {
	pbv2.UnimplementedAICommandServiceServer
	DB            *gorm.DB
	Planner       Planner
	ProcessingKey ed25519.PublicKey
	TaskLifetime  time.Duration
}

type job struct {
	ID, ObjectID                                                       uuid.UUID
	OwnerID, FileID                                                    *uuid.UUID
	ContentGeneration                                                  int64
	Status, RequestDigest                                              string
	Progress                                                           int
	ErrorCode, ErrorMessage                                            *string
	RequestedTargets, PlanInput, CapabilityOutcomes, ResultVersionRefs datatypes.JSON
	CreatedAt, UpdatedAt                                               time.Time
}

func (job) TableName() string { return "ai_jobs" }

func (c *Command) authorize(r *pbv2.ObjectForIndex, token string, id, owner, file uuid.UUID) (aiprotocol.ObjectProcessingGrant, error) {
	var g aiprotocol.ObjectProcessingGrant
	if serviceauth.Verify(c.ProcessingKey, token, "core-processing-v2", &g) != nil ||
		g.RequestID != id || g.OwnerID != owner || g.FileID != file || g.Action != "object.read" ||
		g.ObjectID == uuid.Nil || g.ObjectID.String() != r.GetObjectId() || g.ContentGeneration < 1 ||
		g.ContentGeneration != r.GetContentGeneration() || g.ContentHash != r.GetContentHash() ||
		g.Size < 0 || g.Size != r.GetSize() || g.MediaType != r.GetMediaType() ||
		g.LifecycleRevision != r.GetLifecycleRevision() || g.Deadline <= time.Now().Unix() {
		return g, status.Error(codes.PermissionDenied, "invalid processing grant")
	}
	if digest, err := hex.DecodeString(g.ContentHash); err != nil || len(digest) != 32 || len(g.MediaType) > 255 {
		return g, status.Error(codes.InvalidArgument, "invalid object reference")
	}
	return g, nil
}

func (c *Command) EnsureIndex(ctx context.Context, r *pbv2.EnsureIndexRequest) (*pbv2.Acceptance, error) {
	id, err := uuid.Parse(r.GetRequestId())
	if err != nil || id == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request identity")
	}
	g, err := c.authorize(r.GetObject(), r.GetProcessingGrant(), id, uuid.Nil, uuid.Nil)
	if err != nil {
		return nil, err
	}
	return c.accept(ctx, g, r.GetProcessingGrant(), nil, "", true)
}

func (c *Command) Reprocess(ctx context.Context, r *pbv2.ReprocessRequest) (*pbv2.Acceptance, error) {
	owner, e1 := uuid.Parse(r.GetOwnerId())
	file, e2 := uuid.Parse(r.GetFileId())
	if e1 != nil || e2 != nil || owner == uuid.Nil || file == uuid.Nil || len(r.GetIdempotencyKey()) < 1 || len(r.GetIdempotencyKey()) > 200 || len(r.GetTargets()) > 16 {
		return nil, status.Error(codes.InvalidArgument, "invalid reprocess request")
	}
	g, err := c.authorize(r.GetObject(), r.GetProcessingGrant(), aiprotocol.ReprocessID(owner, r.GetIdempotencyKey()), owner, file)
	if err != nil {
		return nil, err
	}
	return c.accept(ctx, g, r.GetProcessingGrant(), r.GetTargets(), r.GetProfile(), false)
}

func objectLock(tx *gorm.DB, object uuid.UUID, generation int64) error {
	return dblock.Transaction(tx, "ai-object:"+object.String()+":"+strconv.FormatInt(generation, 10))
}

func (c *Command) accept(ctx context.Context, g aiprotocol.ObjectProcessingGrant, token string, targets []string, requestedProfile string, automatic bool) (*pbv2.Acceptance, error) {
	requested := slices.Clone(targets)
	if len(requested) == 0 {
		requested = []string{"all"}
	}
	slices.Sort(requested)
	requested = slices.Compact(requested)
	digest := aiprotocol.HashJSON([]any{g.FileID, requested, requestedProfile})
	if automatic {
		digest = aiprotocol.HashJSON([]any{g.ObjectID, g.ContentGeneration, g.ContentHash})
	}
	result := &pbv2.Acceptance{}
	err := c.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := dblock.Transaction(tx, "ai-job:"+g.RequestID.String()); err != nil {
			return err
		}
		var prior job
		q := tx.Where("id=?", g.RequestID).Find(&prior)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 1 && !automatic {
			if prior.RequestDigest != digest {
				return status.Error(codes.AlreadyExists, "ai.idempotency_conflict")
			}
			result = acceptance(prior, "existing_job")
			return nil
		}
		profile := c.Planner.Profile
		if requestedProfile != "" && requestedProfile != profile.ID {
			return status.Error(codes.InvalidArgument, "invalid AI profile")
		}
		effective, err := aiprotocol.Targets(requested, profile)
		if err != nil {
			if errors.Is(err, aiprotocol.ErrInvalid) {
				return status.Error(codes.InvalidArgument, "invalid targets")
			}
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		if !slices.Contains(c.Planner.ProjectionBackends, "es_qdrant") && len(c.Planner.ProjectionBackends) > 0 &&
			(slices.Contains(effective, "projection_text") || slices.Contains(effective, "projection_vector")) {
			return status.Error(codes.FailedPrecondition, "ai.capability_disabled")
		}
		if !aiprotocol.SupportedSource(g.MediaType) {
			if automatic {
				result.Disposition = "skipped"
				return nil
			}
			return status.Error(codes.FailedPrecondition, "ai.capability_unsupported")
		}
		if err := objectLock(tx, g.ObjectID, g.ContentGeneration); err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO ai_objects(object_id,content_generation,content_hash,size,media_type,profile_id,profile_revision)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, g.ObjectID, g.ContentGeneration, g.ContentHash, g.Size, g.MediaType, profile.ID, profile.Revision).Error; err != nil {
			return err
		}
		var o Object
		if err := tx.Take(&o, "object_id=? AND content_generation=?", g.ObjectID, g.ContentGeneration).Error; err != nil {
			return err
		}
		if o.TombstonedAt != nil {
			if automatic {
				result.Disposition = "skipped"
				return nil
			}
			return status.Error(codes.NotFound, "file unavailable")
		}
		if o.ContentHash != g.ContentHash || o.Size != g.Size {
			return status.Error(codes.AlreadyExists, "object identity conflict")
		}
		if automatic {
			if prior.ID != uuid.Nil && prior.RequestDigest != digest {
				return status.Error(codes.AlreadyExists, "automatic request identity conflict")
			}
			if prior.ID != uuid.Nil && prior.Status != "succeeded" {
				result = acceptance(prior, "existing_job")
				return nil
			}
			var active job
			q := tx.Where("object_id=? AND content_generation=? AND status IN ('pending','running','planning')", g.ObjectID, g.ContentGeneration).
				Order("created_at DESC,id").Limit(1).Find(&active)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected == 1 {
				result = acceptance(active, "existing_job")
				return nil
			}
			compatible, err := compatibleResult(tx, o, profile)
			if err != nil {
				return err
			}
			if compatible {
				result.Disposition = "existing_result"
				return nil
			}
		}
		jobID := g.RequestID
		if automatic && prior.ID != uuid.Nil {
			jobID = uuid.NewSHA1(g.RequestID, []byte(profile.Digest()))
			var sameProfile job
			q := tx.Where("id=?", jobID).Find(&sameProfile)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected == 1 {
				result = acceptance(sameProfile, "existing_job")
				return nil
			}
		}
		j := job{ID: jobID, ObjectID: g.ObjectID, ContentGeneration: g.ContentGeneration, Status: "planning",
			RequestDigest: digest, RequestedTargets: jsonValue(effective), CapabilityOutcomes: jsonValue(map[string]string{}),
			ResultVersionRefs: jsonValue(map[string]string{})}
		if !automatic {
			j.OwnerID, j.FileID = &g.OwnerID, &g.FileID
		}
		input := aiprotocol.Input{
			Intent: aiprotocol.Intent{Version: 2, RequestedAt: time.Now().Unix(), RequestID: g.RequestID, JobID: j.ID,
				OwnerID: g.OwnerID, ObjectID: g.ObjectID, ContentGeneration: g.ContentGeneration,
				ContentHash: g.ContentHash, Size: g.Size, MediaType: g.MediaType, LifecycleRevision: g.LifecycleRevision,
				ProfileID: profile.ID, ProfileRevision: profile.Revision, Targets: effective},
			Profile: profile, ProcessingGrant: token, ObjectGrant: true,
			TextTargetEpoch: max(1, c.Planner.TextEpoch), VectorTargetEpoch: max(1, c.Planner.VectorEpoch),
			TargetEpoch: max(1, c.Planner.TargetEpoch), TargetNamespace: c.Planner.TargetNamespace,
			ProjectionBackends: c.Planner.ProjectionBackends,
		}
		j.PlanInput = jsonValue(savedPlan{Input: input, Deadline: time.Unix(g.Deadline, 0).UTC()})
		if err := tx.Create(&j).Error; err != nil {
			return err
		}
		if err := planJob(tx, &j, o, input, time.Unix(g.Deadline, 0).UTC()); err != nil {
			return err
		}
		result = acceptance(j, "accepted")
		return nil
	})
	return result, err
}

func acceptance(j job, disposition string) *pbv2.Acceptance {
	targets, _ := decode[[]string](j.RequestedTargets)
	state := j.Status
	if state == "planning" {
		state = "pending"
	}
	return &pbv2.Acceptance{JobId: j.ID.String(), State: state, Targets: targets, Disposition: disposition}
}

func wants(targets []string, target string) bool { return slices.Contains(targets, target) }

func stageKey(kind string) string {
	return strings.TrimPrefix(kind, "ai.")
}

func compatibleResult(tx *gorm.DB, o Object, profile aiprotocol.Profile) (bool, error) {
	if o.ActiveContentVersionID == nil || profile.EnableVectors && o.ActiveEmbeddingSetID == nil || profile.EnableSummary && o.ActiveSummaryID == nil {
		return false, nil
	}
	compatible, err := sourceCompatible(tx, o, profile)
	if err != nil || !compatible {
		return compatible, err
	}
	err = tx.Raw(`SELECT EXISTS (SELECT 1 FROM ai_content_versions WHERE id=? AND source_id=? AND chunker_version=? AND retired_at IS NULL)
 AND (NOT ? OR EXISTS (SELECT 1 FROM ai_embedding_sets WHERE id=? AND content_version_id=? AND provider=? AND model=? AND revision=? AND dimension=? AND retired_at IS NULL))
 AND (NOT ? OR EXISTS (SELECT 1 FROM ai_summaries WHERE id=? AND source_id=? AND provider=? AND chat_model=? AND revision=? AND prompt_version=? AND retired_at IS NULL))`,
		o.ActiveContentVersionID, o.ActiveSourceID, profile.Chunker, profile.EnableVectors, o.ActiveEmbeddingSetID, o.ActiveContentVersionID,
		profile.EmbeddingProvider, profile.EmbeddingModel, profile.EmbeddingRevision, profile.Dimension, profile.EnableSummary,
		o.ActiveSummaryID, o.ActiveSourceID, profile.SummaryProvider, profile.SummaryModel, profile.SummaryRevision, profile.Prompt).Scan(&compatible).Error
	return compatible, err
}
