package core

import (
	"context"
	"crypto/ed25519"
	"errors"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type IndexNotifier struct {
	DB       *gorm.DB
	Client   pbv2.AICommandServiceClient
	Key      ed25519.PrivateKey
	Lifetime time.Duration
}

func (n *IndexNotifier) ProcessingGrant(ctx context.Context, requestID, owner, file, object uuid.UUID, generation int64) (*pbv2.ObjectForIndex, string, error) {
	var row struct {
		ObjectID                              uuid.UUID
		ContentGeneration, SizeBytes, Version int64
		SHA256, MimeType                      string
	}
	db := n.DB.WithContext(ctx)
	q := db.Table("file_objects o").Select("o.id AS object_id,o.content_generation,o.size_bytes,o.version,o.sha256,o.mime_type").
		Where("o.status='ready' AND o.reference_count>0")
	if owner != uuid.Nil {
		q = q.Joins("JOIN file_entries e ON e.object_id=o.id").Where("e.id=? AND e.owner_id=? AND e.deleted_at IS NULL", file, owner)
	} else {
		q = q.Where("o.id=? AND o.content_generation=?", object, generation)
	}
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", status.Error(codes.NotFound, "file unavailable")
		}
		return nil, "", err
	}
	mediaType, err := outbox.AIResourceMediaType(db, row.ObjectID, row.MimeType)
	if err != nil {
		return nil, "", err
	}
	input := &pbv2.ObjectForIndex{ObjectId: row.ObjectID.String(), ContentGeneration: row.ContentGeneration,
		ContentHash: row.SHA256, Size: row.SizeBytes, MediaType: mediaType, LifecycleRevision: row.Version}
	if requestID == uuid.Nil {
		requestID = IndexRequestID(row.ObjectID, row.ContentGeneration)
	}
	expires := time.Now().Add(n.Lifetime).Unix()
	grant := aiprotocol.ObjectProcessingGrant{RequestID: requestID, ObjectID: row.ObjectID,
		ContentGeneration: row.ContentGeneration, ContentHash: row.SHA256, Size: row.SizeBytes, MediaType: mediaType,
		LifecycleRevision: row.Version, OwnerID: owner, FileID: file, Deadline: expires, Action: "object.read"}
	token, err := serviceauth.Sign(n.Key, "core-processing-v2", expires, grant)
	return input, token, err
}

func IndexRequestID(object uuid.UUID, generation int64) uuid.UUID {
	return uuid.NewSHA1(object, []byte(aiprotocol.HashJSON([]any{"ensure-index", generation})))
}

func (n *IndexNotifier) EnsureIndex(ctx context.Context, object uuid.UUID, generation int64) error {
	if n == nil {
		return nil
	}
	id := IndexRequestID(object, generation)
	ref, grant, err := n.ProcessingGrant(ctx, id, uuid.Nil, uuid.Nil, object, generation)
	if err != nil {
		return err
	}
	_, err = n.Client.EnsureIndex(ctx, &pbv2.EnsureIndexRequest{RequestId: id.String(), Object: ref, ProcessingGrant: grant})
	return err
}
