package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/eventcontract"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"time"
)

type aiProfileKey struct{}

func WithAIProfile(ctx context.Context, id, revision string) context.Context {
	return context.WithValue(ctx, aiProfileKey{}, [2]string{id, revision})
}

// ReadyAIIntent appends the first resource intent in the same transaction as
// object readiness. Reusing a content-addressed object does not call a model.
func ReadyAIIntent(ctx context.Context, tx *gorm.DB, id uuid.UUID) error {
	profile, _ := ctx.Value(aiProfileKey{}).([2]string)
	if profile[0] == "" {
		profile = [2]string{"default", "v1"}
	}
	var row struct {
		ContentGeneration, SizeBytes, Version int64
		SHA256, MimeType                      string
	}
	if err := tx.Table("file_objects").Select("content_generation,size_bytes,version,sha256,mime_type").Where("id=? AND status='ready'", id).Take(&row).Error; err != nil {
		return err
	}
	mediaType, err := AIResourceMediaType(tx, id, row.MimeType)
	if err != nil {
		return err
	}
	row.MimeType = mediaType
	requestID := uuid.NewSHA1(id, []byte(fmt.Sprintf("ai.v2.ready:%d", row.ContentGeneration)))
	q := tx.Exec(`INSERT INTO ai_resource_intents(object_id,content_generation,last_request_id,profile_id,profile_revision) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, id, row.ContentGeneration, requestID, profile[0], profile[1])
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 0 {
		return nil
	}
	in := aiprotocol.Intent{Version: 2, RequestedAt: time.Now().Unix(), RequestID: requestID, ObjectID: id, ContentGeneration: row.ContentGeneration, ContentHash: row.SHA256, Size: row.SizeBytes, MediaType: row.MimeType, LifecycleRevision: row.Version, Seqs: aiprotocol.Seqs{Source: 1, Text: 1, Vector: 1, Summary: 1}, ProfileID: profile[0], ProfileRevision: profile[1], Targets: []string{"source", "text", "vectors", "summary"}}
	return AddTyped(ctx, tx, eventcontract.EnvelopeInput{EventType: aiprotocol.IntentEvent, AggregateID: id, AggregateVersion: row.Version, Producer: "core", Payload: in})
}

// AIResourceMediaType exposes no file name to AI. The core freezes only an
// effective parser media type; later rename/move never invokes a model.
func AIResourceMediaType(tx *gorm.DB, id uuid.UUID, mime string) (string, error) {
	if !aiprotocol.BinaryMediaType(mime) {
		return mime, nil
	}
	var source bool
	if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM file_entries WHERE object_id=? AND deleted_at IS NULL AND lower(name) ~ ?)", id, aiprotocol.SourceNamePattern).Scan(&source).Error; err != nil {
		return "", err
	}
	if source {
		return "text/plain", nil
	}
	return mime, nil
}

func TombstoneAI(tx *gorm.DB, id uuid.UUID, generation, revision int64) error {
	event := uuid.NewSHA1(id, []byte(fmt.Sprintf("core-ai-retire:%d:%d", generation, revision)))
	return AddRetirementTask(tx, event, aiprotocol.Tombstone{ObjectID: id, ContentGeneration: generation, LifecycleRevision: revision})
}

func AddRetirementTask(tx *gorm.DB, event uuid.UUID, tomb aiprotocol.Tombstone) error {
	if event == uuid.Nil || tomb.Validate() != nil {
		return asynccontrol.ErrInvalid
	}
	var now time.Time
	if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
		return err
	}
	resource := fmt.Sprintf("object:%s:%d", tomb.ObjectID, tomb.ContentGeneration)
	in := aiprotocol.Retirement{EventID: event, Tombstone: tomb}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	plan := asynccontrol.TaskPlan{ID: uuid.NewSHA1(event, []byte("core-retirement-task")), Version: 1, Deadline: now.UTC().Add(24 * time.Hour),
		Nodes: []asynccontrol.PlanNode{{Key: "retire", Kind: asynccontrol.CoreRetireTask, ResourceKey: resource, ShardKey: resource, Input: raw}}}
	body, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	q := tx.Exec(`INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,event_version,aggregate_version,producer,payload)
 VALUES(?,'file_object',?,?,1,?,'core',?::jsonb) ON CONFLICT(id) DO NOTHING`, plan.ID, tomb.ObjectID, asynccontrol.TaskPlanEvent, tomb.LifecycleRevision, string(body))
	if q.Error != nil || q.RowsAffected == 1 {
		return q.Error
	}
	var matches bool
	if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM outbox_events WHERE id=? AND event_type=? AND payload->'nodes'->0->'input'=?::jsonb)`,
		plan.ID, asynccontrol.TaskPlanEvent, string(raw)).Scan(&matches).Error; err != nil {
		return err
	}
	if !matches {
		return asynccontrol.ErrConflict
	}
	return nil
}
