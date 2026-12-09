// Package asyncjobs adapts domain contracts to the independent control plane.
package asyncjobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asyncprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/eventcontract"
	"github.com/11bronx11/bx_yunpan/backend/internal/objectstore"
	"github.com/11bronx11/bx_yunpan/backend/internal/storageops"
	"github.com/11bronx11/bx_yunpan/backend/internal/upload"
)

type Planner struct {
	ProtocolVersion int
	AIIntent        func(aiprotocol.Intent) (asynccontrol.Spec, error)
	Read            *gorm.DB
	AI, Search      bool
	GCDelay         time.Duration
	OutputSafety    time.Duration
}

func pack(kind, key, owner, resource string, in asyncprotocol.Input) asynccontrol.Spec {
	b, _ := json.Marshal(in)
	if owner == "" {
		owner = resource
	}
	shard := owner
	if shard == "" {
		shard = resource
	}
	return asynccontrol.Spec{Kind: kind, SemanticKey: key, OwnerKey: owner, ResourceKey: resource, ShardKey: shard, Input: b}
}

type outboxTaskContext struct {
	Input        *asyncprotocol.Input `json:"input"`
	Kind         string               `json:"kind"`
	AvailableAt  time.Time            `json:"available_at"`
	CreatedAt    time.Time            `json:"created_at"`
	GCEligibleAt time.Time            `json:"gc_eligible_at"`
	Ignore       bool                 `json:"ignore"`
}

// PlanOutbox registers Core work using only the persisted event and its task context.
func (p *Planner) PlanOutbox(ctx context.Context, e asynccontrol.Event) ([]asynccontrol.Spec, error) {
	switch e.EventType {
	case eventcontract.EventStorageOperationRecoverV1, eventcontract.EventUploadOperationRecoverV1,
		eventcontract.EventObjectVerifyRequestedV1, eventcontract.EventObjectReadyV1,
		eventcontract.EventMediaThumbnailRequestedV1, eventcontract.EventObjectGCRequestedV1:
		var data outboxTaskContext
		if json.Unmarshal(e.TaskContext, &data) != nil || (!data.Ignore && data.Input == nil) {
			return nil, fmt.Errorf("%w: missing Core outbox task context", asynccontrol.ErrInvalid)
		}
		if data.Ignore {
			return nil, nil
		}
		in := *data.Input
		switch e.EventType {
		case eventcontract.EventStorageOperationRecoverV1, eventcontract.EventUploadOperationRecoverV1:
			if in.OperationID != e.AggregateID || data.Kind == "" || data.AvailableAt.IsZero() ||
				(data.Kind == storageops.MultipartComplete && (in.SessionID == uuid.Nil || in.OwnerID == uuid.Nil)) {
				return nil, asynccontrol.ErrInvalid
			}
			owner, resource := "", "operation:"+in.OperationID.String()
			if in.SessionID != uuid.Nil {
				owner, resource = "owner:"+in.OwnerID.String(), "session:"+in.SessionID.String()
			}
			if in.ObjectID != uuid.Nil {
				resource = "object:" + in.ObjectID.String()
			}
			task := pack(data.Kind, data.Kind+":"+in.OperationID.String(), owner, resource, in)
			task.NotBefore = data.AvailableAt
			if data.Kind == "multipart.sweep" {
				task.NotBefore = data.CreatedAt.Add(p.outputSafety())
			}
			return []asynccontrol.Spec{task}, nil
		case eventcontract.EventObjectVerifyRequestedV1:
			if in.SessionID != e.AggregateID || in.OwnerID == uuid.Nil || in.Bucket == "" || in.Key == "" {
				return nil, asynccontrol.ErrInvalid
			}
			return []asynccontrol.Spec{pack("upload.verify", "upload.verify:"+in.SessionID.String()+":v1",
				"owner:"+in.OwnerID.String(), "session:"+in.SessionID.String(), in)}, nil
		default:
			if in.ObjectID != e.AggregateID || in.ContentGeneration < 1 || in.Bucket == "" || in.Key == "" {
				return nil, asynccontrol.ErrInvalid
			}
			resource := "object:" + in.ObjectID.String()
			if e.EventType == eventcontract.EventObjectGCRequestedV1 {
				task := pack("object.authorize_delete", fmt.Sprintf("object.gc:%s:%d:%d", in.ObjectID, in.ContentGeneration, in.DeletionGeneration), "", resource, in)
				eligible := data.GCEligibleAt
				if eligible.IsZero() {
					eligible = e.CreatedAt
				}
				task.NotBefore = eligible.Add(p.GCDelay)
				return []asynccontrol.Spec{task}, nil
			}
			key := fmt.Sprintf("thumbnail:%s:%d:v1", in.ObjectID, in.ContentGeneration)
			return []asynccontrol.Spec{pack("thumbnail", key, "", resource, in)}, nil
		}
	default:
		return p.Plan(ctx, e)
	}
}

func (p *Planner) outputSafety() time.Duration {
	if p.OutputSafety == 0 {
		return time.Hour
	}
	return p.OutputSafety
}

// Plan resolves historical events for the offline importer and its fixtures.
func (p *Planner) Plan(ctx context.Context, e asynccontrol.Event) ([]asynccontrol.Spec, error) {
	var tasks []asynccontrol.Spec
	switch e.EventType {
	case readprotocol.Event:
		var bundle readprotocol.Bundle
		if json.Unmarshal(e.Payload, &bundle) != nil || bundle.Validate() != nil || bundle.Source != "core" {
			return nil, asynccontrol.ErrInvalid
		}
		// During a v2 expansion rollout, retain the fact in the source/inbox
		// without creating a task that requires the v3-only cache worker.
		// Conditional reads cannot be enabled in v2; activation uses a cold
		// namespace after all writers and the v3 handover have been audited.
		if p.ProtocolVersion != 3 {
			return nil, nil
		}
		key := "cache.version.publish:" + e.ID.String()
		return []asynccontrol.Spec{{Kind: readprotocol.TaskKind, SemanticKey: key, OwnerKey: "cache:" + bundle.Scopes[0].OwnerID.String(), ResourceKey: key, ShardKey: key, Input: json.RawMessage(e.Payload)}}, nil

	case aiprotocol.IntentEvent, aiprotocol.TombstoneEvent, eventcontract.EventAIIndexRequestedV1, eventcontract.EventAIReprocessRequestedV1:
		return nil, nil

	case eventcontract.EventStorageOperationRecoverV1, eventcontract.EventUploadOperationRecoverV1:
		db := p.Read.WithContext(ctx)
		var payload eventcontract.StorageOperationRecoverV1
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			return nil, fmt.Errorf("%w: storage payload", asynccontrol.ErrInvalid)
		}
		var op storageops.Operation
		if err := db.First(&op, "id=?", payload.OperationID).Error; err != nil {
			return nil, missingResource(err)
		}
		in := asyncprotocol.Input{OperationID: op.ID, Bucket: op.SourceBucket, Key: op.SourceKey, TargetBucket: op.TargetBucket, TargetKey: op.TargetKey, UploadID: op.StorageUploadID}
		if op.OperationType == "multipart.create" {
			in.UploadID = ""
		}
		owner, resource := "", "operation:"+op.ID.String()
		if op.UploadSessionID != nil {
			var s upload.Session
			if err := db.First(&s, "id=?", *op.UploadSessionID).Error; err != nil {
				return nil, missingResource(err)
			}
			in.SessionID = s.ID
			in.OwnerID = s.UserID
			in.SHA256 = s.DeclaredSHA256
			in.Size = s.SizeBytes
			in.Mime = s.MimeType
			owner = "owner:" + s.UserID.String()
			resource = "session:" + s.ID.String()
			if op.OperationType == storageops.MultipartComplete {
				var parts []upload.Part
				if err := db.Where("session_id=?", s.ID).Order("part_number").Find(&parts).Error; err != nil {
					return nil, missingResource(err)
				}
				for _, part := range parts {
					in.Parts = append(in.Parts, asyncprotocol.Part{Number: part.PartNumber, ETag: part.ETag})
				}
			}
		}
		if op.ObjectID != nil {
			var o objectstore.Object
			if err := db.First(&o, "id=?", *op.ObjectID).Error; err != nil {
				return nil, missingResource(err)
			}
			in.ObjectID = o.ID
			in.ContentGeneration = o.ContentGeneration
			in.DeletionGeneration = o.GCGeneration
			resource = "object:" + o.ID.String()
			if op.OperationType == storageops.ObjectDelete {
				if o.Status != "deleting" || o.ObjectKey != op.SourceKey {
					return nil, nil
				}
				if err := db.Table("object_variants").Where("object_id=?", o.ID).Pluck("object_key", &in.VariantKeys).Error; err != nil {
					return nil, missingResource(err)
				}
			}
		}
		task := pack(op.OperationType, op.OperationType+":"+op.ID.String(), owner, resource, in)
		task.NotBefore = op.AvailableAt
		if op.OperationType == "multipart.sweep" {
			task.NotBefore = op.CreatedAt.Add(p.outputSafety())
		}
		tasks = append(tasks, task)
	case eventcontract.EventUploadExpiryRequestedV1:
		var in eventcontract.UploadExpiryRequestedV1
		if err := json.Unmarshal(e.Payload, &in); err != nil {
			return nil, fmt.Errorf("%w: expiry", asynccontrol.ErrInvalid)
		}
		t := pack("upload.expire", "upload.expire:"+in.UploadID.String(), "owner:"+in.OwnerID.String(), "session:"+in.UploadID.String(), asyncprotocol.Input{SessionID: in.UploadID, OwnerID: in.OwnerID})
		t.NotBefore = in.ExpiresAt
		tasks = append(tasks, t)
	case eventcontract.EventObjectVerifyRequestedV1:
		var s upload.Session
		if err := p.Read.WithContext(ctx).First(&s, "id=?", e.AggregateID).Error; err != nil {
			return nil, missingResource(err)
		}
		tasks = append(tasks, pack("upload.verify", "upload.verify:"+s.ID.String()+":v1", "owner:"+s.UserID.String(), "session:"+s.ID.String(), asyncprotocol.Input{SessionID: s.ID, OwnerID: s.UserID, Bucket: s.Bucket, Key: s.ObjectKey, SHA256: s.DeclaredSHA256, Size: s.SizeBytes, Mime: s.MimeType}))
	case eventcontract.EventObjectReadyV1, eventcontract.EventMediaThumbnailRequestedV1, eventcontract.EventObjectGCRequestedV1:
		var o objectstore.Object
		if err := p.Read.WithContext(ctx).First(&o, "id=?", e.AggregateID).Error; err != nil {
			return nil, missingResource(err)
		}
		resource := "object:" + o.ID.String()
		in := asyncprotocol.Input{ObjectID: o.ID, ContentGeneration: o.ContentGeneration, Bucket: o.Bucket, Key: o.ObjectKey, SHA256: o.SHA256, Size: o.SizeBytes, Mime: o.MimeType}
		if e.EventType == eventcontract.EventObjectGCRequestedV1 {
			in.DeletionGeneration = o.GCGeneration
			if o.Status == "ready" && o.ReferenceCount == 0 {
				t := pack("object.authorize_delete", fmt.Sprintf("object.gc:%s:%d:%d", o.ID, o.ContentGeneration, o.GCGeneration), "", resource, in)
				t.NotBefore = e.CreatedAt.Add(p.GCDelay)
				if o.GCEligibleAt != nil {
					t.NotBefore = o.GCEligibleAt.Add(p.GCDelay)
				}
				tasks = append(tasks, t)
			}
		} else if o.Status == "ready" {
			key := fmt.Sprintf("%s:%d", o.ID, o.ContentGeneration)
			tasks = append(tasks, pack("thumbnail", "thumbnail:"+key+":v1", "", resource, in))
		}
	default:
		if _, ok := eventcontract.Lookup(e.EventType); !ok {
			return nil, fmt.Errorf("%w: unknown event %s", asynccontrol.ErrInvalid, e.EventType)
		}
	}

	return tasks, nil
}

func searchPayload(e asynccontrol.Event) []byte {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(e.Payload, &fields)
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	fields["event_id"], _ = json.Marshal(e.ID)
	fields["event_type"], _ = json.Marshal(e.EventType)
	if e.AggregateVersion != nil {
		fields["aggregate_version"], _ = json.Marshal(e.AggregateVersion)
	}
	b, _ := json.Marshal(fields)
	return b
}

func missingResource(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("%w: referenced business resource no longer exists", asynccontrol.ErrInvalid)
	}
	return err
}

// legacyAIPlan is used only by the offline importer to preserve original
// semantic identities, consumed budgets and durable results for AI migration.
func (p *Planner) legacyAIPlan(ctx context.Context, e asynccontrol.Event, tasks []asynccontrol.Spec) ([]asynccontrol.Spec, error) {
	if p.AI && (e.EventType == eventcontract.EventObjectReadyV1 || e.EventType == eventcontract.EventAIIndexRequestedV1) {
		var o objectstore.Object
		if err := p.Read.WithContext(ctx).First(&o, "id=?", e.AggregateID).Error; err != nil {
			return nil, err
		}
		if o.Status == "ready" {
			in := asyncprotocol.Input{ObjectID: o.ID, ContentGeneration: o.ContentGeneration, Bucket: o.Bucket, Key: o.ObjectKey, SHA256: o.SHA256, Size: o.SizeBytes, Mime: o.MimeType}
			tasks = append(tasks, pack("ai.index", fmt.Sprintf("ai.index:%s:%d:v1", o.ID, o.ContentGeneration), "", "object:"+o.ID.String(), in))
		}
	}
	if p.AI && e.EventType == eventcontract.EventAIReprocessRequestedV1 {
		var v eventcontract.AIReprocessRequestedV1
		if json.Unmarshal(e.Payload, &v) != nil {
			return nil, asynccontrol.ErrInvalid
		}
		var owner struct{ OwnerID uuid.UUID }
		if err := p.Read.WithContext(ctx).Table("async_tasks").Select("owner_id").Where("id=?", v.TaskID).Scan(&owner).Error; err != nil {
			return nil, err
		}
		tasks = append(tasks, pack("ai.reprocess", "ai.reprocess:"+v.TaskID.String(), "owner:"+owner.OwnerID.String(), "object:"+v.ObjectID.String(), asyncprotocol.Input{ObjectID: v.ObjectID, OwnerID: owner.OwnerID, EventID: v.TaskID, OriginalPayload: e.Payload}))
	}
	return tasks, nil
}
