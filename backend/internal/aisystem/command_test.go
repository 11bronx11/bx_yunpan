package aisystem

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestTaskChainCommandReplayAndTombstone(t *testing.T) {
	db := testdb.AI(t)
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cmd := &Command{DB: db, ProcessingKey: pub, TaskLifetime: time.Hour,
		Planner: Planner{Profile: aiprotocol.Profile{ID: "test", Revision: "v1", EnableSummary: true}, ProjectionBackends: []string{"postgres"}}}
	object := uuid.New()
	request := func(generation int64, id, owner, file uuid.UUID) (*pbv2.ObjectForIndex, string) {
		t.Helper()
		obj := &pbv2.ObjectForIndex{ObjectId: object.String(), ContentGeneration: generation, ContentHash: strings.Repeat("a", 64),
			Size: 4, MediaType: "text/plain", LifecycleRevision: 1}
		expires := time.Now().Add(time.Hour).Unix()
		grant, err := serviceauth.Sign(priv, "core-processing-v2", expires, aiprotocol.ObjectProcessingGrant{RequestID: id, ObjectID: object,
			ContentGeneration: generation, ContentHash: obj.ContentHash, Size: obj.Size, MediaType: obj.MediaType, LifecycleRevision: 1,
			OwnerID: owner, FileID: file, Deadline: expires, Action: "object.read"})
		if err != nil {
			t.Fatal(err)
		}
		return obj, grant
	}
	event := &pbv2.RetireObjectRequest{EventId: uuid.NewString(), ObjectId: object.String(), ContentGeneration: 1, LifecycleRevision: 2}
	for range 2 {
		r, err := cmd.RetireObject(ctx, event)
		if err != nil || r.GetDisposition() != "retired" {
			t.Fatal(r, err)
		}
	}
	event.LifecycleRevision++
	if _, err := cmd.RetireObject(ctx, event); status.Code(err) != codes.AlreadyExists {
		t.Fatal(err)
	}
	id := uuid.New()
	input, grant := request(1, id, uuid.Nil, uuid.Nil)
	r, err := cmd.EnsureIndex(ctx, &pbv2.EnsureIndexRequest{RequestId: id.String(), Object: input, ProcessingGrant: grant})
	if err != nil || r.GetDisposition() != "skipped" {
		t.Fatal(r, err)
	}
	input.ContentGeneration++
	if _, err := cmd.EnsureIndex(ctx, &pbv2.EnsureIndexRequest{RequestId: id.String(), Object: input, ProcessingGrant: grant}); status.Code(err) != codes.PermissionDenied {
		t.Fatal(err)
	}
	owner, file := uuid.New(), uuid.New()
	id = aiprotocol.ReprocessID(owner, "stable")
	input, grant = request(2, id, owner, file)
	rebuild := &pbv2.ReprocessRequest{IdempotencyKey: "stable", OwnerId: owner.String(), FileId: file.String(), Object: input,
		ProcessingGrant: grant, Targets: []string{"summary"}}
	initial, err := cmd.Reprocess(ctx, rebuild)
	if err != nil || initial.GetJobId() != id.String() || initial.GetDisposition() != "accepted" {
		t.Fatal(initial, err)
	}
	cmd.Planner.Profile.Revision = "v2"
	r, err = cmd.Reprocess(ctx, rebuild)
	if err != nil || r.GetJobId() != id.String() || r.GetDisposition() != "existing_job" {
		t.Fatal(r, err)
	}
	rebuild.Targets = []string{"source"}
	if _, err = cmd.Reprocess(ctx, rebuild); status.Code(err) != codes.AlreadyExists {
		t.Fatal(err)
	}
	var jobs, plans, cachePlans int64
	if err := db.Model(&job{}).Count(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("ai_task_outbox").Count(&plans).Error; err != nil || jobs != 1 || plans != 5 {
		t.Fatal(jobs, plans, err)
	}
	if err := db.Table("ai_task_outbox").Where("payload->'nodes'->0->>'kind'='cache.ai.version.publish'").
		Count(&cachePlans).Error; err != nil || cachePlans != 2 {
		t.Fatal(cachePlans, err)
	}
}
