package aisystem

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai"
	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	corepb "github.com/11bronx11/bx_yunpan/backend/internal/core/pb"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/serviceauth"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type sharedBuildFixture struct {
	db      *gorm.DB
	store   *asynccontrol.Store
	command *Command
	worker  *DirectWorker
	relay   asynccontrol.Relay
	leader  uuid.UUID
	key     ed25519.PrivateKey
	ref     *pbv2.ObjectForIndex
}

type sharedBuildParser struct{ calls int }

func (p *sharedBuildParser) Parse(context.Context, ai.ParseRequest) (ai.ParseResult, error) {
	p.calls++
	return ai.ParseResult{Sections: []ai.Section{{Text: "Shared text for indexing", Kind: "paragraph"}}}, nil
}

func newSharedBuildFixture(t *testing.T) sharedBuildFixture {
	t.Helper()
	db, store := directDatabases(t)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	in := testInput()
	in.Profile.EnableVectors = false
	body := []byte("Shared text for indexing")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(server.Close)
	ref := &pbv2.ObjectForIndex{ObjectId: in.Intent.ObjectID.String(), ContentGeneration: 1, ContentHash: aiprotocol.Hash(body),
		Size: int64(len(body)), MediaType: "text/plain", LifecycleRevision: 1}
	leader, ok, err := store.AcquireModule(context.Background(), "relay", "test")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	return sharedBuildFixture{db: db, store: store, key: key, ref: ref, leader: leader,
		command: &Command{DB: db, ProcessingKey: pub, Planner: Planner{Profile: in.Profile, ProjectionBackends: []string{"postgres"}}},
		worker: &DirectWorker{Publisher: &Publisher{DB: db, Control: store}, Computer: &Computer{
			DB: db, Profile: in.Profile, Parser: &sharedBuildParser{}, HTTP: server.Client(), SummaryCalls: 16,
			Summary: ai.NewProvider(config.AI{Provider: "fake", Dimension: 1024}),
			Core:    sourceTestCore{object: &corepb.ProcessingResponse{ReadUrl: server.URL, Size: ref.Size, Sha256: ref.ContentHash}},
		}},
		relay: asynccontrol.Relay{Control: store, Business: db, Source: "ai-task-primary",
			SourceTable: "ai_task_outbox", PlanDomain: asynccontrol.EffectAI, Rows: 100, Bytes: 1 << 20},
	}
}

func (f sharedBuildFixture) grant(t *testing.T, id, owner, file uuid.UUID) string {
	t.Helper()
	deadline := time.Now().Add(time.Hour).Unix()
	token, err := serviceauth.Sign(f.key, "core-processing-v2", deadline, aiprotocol.ObjectProcessingGrant{
		RequestID: id, OwnerID: owner, FileID: file, ObjectID: uuid.MustParse(f.ref.ObjectId), ContentGeneration: 1,
		ContentHash: f.ref.ContentHash, Size: f.ref.Size, MediaType: f.ref.MediaType, LifecycleRevision: 1,
		Action: "object.read", Deadline: deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (f sharedBuildFixture) request(t *testing.T, owner, file uuid.UUID, key string, targets ...string) *pbv2.ReprocessRequest {
	t.Helper()
	return &pbv2.ReprocessRequest{OwnerId: owner.String(), FileId: file.String(), IdempotencyKey: key, Targets: targets,
		Object: f.ref, ProcessingGrant: f.grant(t, aiprotocol.ReprocessID(owner, key), owner, file)}
}

func (f sharedBuildFixture) submit(t *testing.T, r *pbv2.ReprocessRequest) *pbv2.Acceptance {
	t.Helper()
	result, err := f.command.Reprocess(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f sharedBuildFixture) stages(t *testing.T, id string) []string {
	t.Helper()
	var targets []string
	if err := f.db.Table("ai_job_stages").Where("job_id=?", id).Order("target").Pluck("target", &targets).Error; err != nil {
		t.Fatal(err)
	}
	return targets
}

func (f sharedBuildFixture) run(t *testing.T, queue string) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.relay.Step(ctx, f.leader); err != nil {
		t.Fatal(err)
	}
	reserved, ok, err := f.store.Reserve(ctx, queue)
	if err != nil || !ok {
		t.Fatal(queue, ok, err)
	}
	task, ok, err := f.store.Claim(ctx, reserved.Notice())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	result, _, err := f.worker.Execute(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Complete(ctx, task, result); err != nil {
		t.Fatal(err)
	}
}

func (f sharedBuildFixture) reconcile(t *testing.T) {
	t.Helper()
	if err := ReconcileJobs(context.Background(), f.db, f.store, 32); err != nil {
		t.Fatal(err)
	}
}

func (f sharedBuildFixture) query(t *testing.T, owner, file uuid.UUID, id string) (*pbv2.GetJobResponse, error) {
	t.Helper()
	expires := time.Now().Add(time.Minute).Unix()
	grant, err := serviceauth.Sign(f.key, "core-retrieval-v1", expires, aiprotocol.ScopeGrant{Principal: owner,
		Scope: aiprotocol.Scope{Mode: "selected", FileIDs: []uuid.UUID{file}}, Action: "retrieve", ExpiresAt: expires})
	if err != nil {
		t.Fatal(err)
	}
	q := &Query{DB: f.db, Core: &scopeClient{file: &corepb.FileRef{FileId: file.String(),
		ObjectId: f.ref.ObjectId, ContentGeneration: 1, MimeType: f.ref.MediaType}}}
	return q.GetJob(context.Background(), &pbv2.GetJobRequest{JobId: id, Grant: grant})
}

func TestSharedBuildAutomaticManualAndCooldown(t *testing.T) {
	f := newSharedBuildFixture(t)
	ctx := context.Background()
	autoID := uuid.New()
	automatic := &pbv2.EnsureIndexRequest{RequestId: autoID.String(), Object: f.ref,
		ProcessingGrant: f.grant(t, autoID, uuid.Nil, uuid.Nil)}
	if result, err := f.command.EnsureIndex(ctx, automatic); err != nil || result.GetDisposition() != "accepted" {
		t.Fatal(result, err)
	}
	owners, files := [2]uuid.UUID{uuid.New(), uuid.New()}, [2]uuid.UUID{uuid.New(), uuid.New()}
	var results [2]*pbv2.Acceptance
	var errs [2]error
	var wg sync.WaitGroup
	for i := range owners {
		request := f.request(t, owners[i], files[i], "shared", "all")
		wg.Go(func() { results[i], errs[i] = f.command.Reprocess(ctx, request) })
	}
	wg.Wait()
	for i, result := range results {
		if errs[i] != nil || result.GetDisposition() != "existing_job" || result.GetState() != "pending" ||
			result.GetJobId() != aiprotocol.ReprocessID(owners[i], "shared").String() || len(f.stages(t, result.GetJobId())) != 0 {
			t.Fatal(result, errs[i])
		}
		if own, err := f.query(t, owners[i], files[i], result.JobId); err != nil || own.Status != "pending" {
			t.Fatal(own, err)
		}
		if _, err := f.query(t, owners[1-i], files[1-i], result.JobId); status.Code(err) != codes.NotFound {
			t.Fatal(err)
		}
	}
	f.run(t, "ai-content")
	f.run(t, "ai-content")
	f.run(t, "ai-summary")
	f.reconcile(t)
	if calls := f.worker.Computer.Parser.(*sharedBuildParser).calls; calls != 1 {
		t.Fatal("parse calls", calls)
	}
	var text string
	for i, result := range results {
		own, err := f.query(t, owners[i], files[i], result.JobId)
		if err != nil || own.Status != "succeeded" || own.ResultVersionRefs["text"] == "" {
			t.Fatal(own, err)
		}
		if text != "" && text != own.ResultVersionRefs["text"] {
			t.Fatal("different shared versions", text, own.ResultVersionRefs)
		}
		text = own.ResultVersionRefs["text"]
	}
	reuse := f.submit(t, f.request(t, owners[0], files[0], "recent"))
	own, err := f.query(t, owners[0], files[0], reuse.JobId)
	if err != nil || reuse.Disposition != "existing_result" || reuse.State != "pending" ||
		own.Status != "succeeded" || own.ResultVersionRefs["text"] != text || len(f.stages(t, reuse.JobId)) != 0 {
		t.Fatal(reuse, own, err)
	}
	if err := f.db.Exec("UPDATE ai_commit_receipts SET committed_at=clock_timestamp()-interval '61 seconds' WHERE object_id=?", f.ref.ObjectId).Error; err != nil {
		t.Fatal(err)
	}
	if result, err := f.command.EnsureIndex(ctx, automatic); err != nil || result.GetDisposition() != "existing_result" {
		t.Fatal(result, err)
	}
	fresh := f.submit(t, f.request(t, owners[1], files[1], "after-window"))
	if fresh.Disposition != "accepted" || !slices.Equal(f.stages(t, fresh.JobId), []string{"source", "summary", "text"}) {
		t.Fatal(fresh)
	}
	if result, err := f.command.EnsureIndex(ctx, automatic); err != nil || result.GetJobId() != fresh.JobId {
		t.Fatal(result, err)
	}
}

func TestSharedBuildFillsMissingTargetsAndRetriesImmediately(t *testing.T) {
	f := newSharedBuildFixture(t)
	ownerA, ownerB, fileA, fileB := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	first := f.submit(t, f.request(t, ownerA, fileA, "initial"))
	f.run(t, "ai-content")
	f.run(t, "ai-content")
	f.run(t, "ai-summary")
	f.reconcile(t)
	if err := f.db.Exec("UPDATE ai_commit_receipts SET committed_at=clock_timestamp()-interval '61 seconds' WHERE object_id=?", f.ref.ObjectId).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("UPDATE ai_objects SET active_summary_id=NULL WHERE object_id=?", f.ref.ObjectId).Error; err != nil {
		t.Fatal(err)
	}

	text := f.submit(t, f.request(t, ownerA, fileA, "text", "text"))
	summary := f.submit(t, f.request(t, ownerB, fileB, "summary", "summary"))
	if text.Disposition != "accepted" || summary.State != "pending" || len(f.stages(t, summary.JobId)) != 0 {
		t.Fatal(first, text, summary)
	}
	f.run(t, "ai-content")
	f.reconcile(t)
	f.reconcile(t)
	if !slices.Equal(f.stages(t, summary.JobId), []string{"summary"}) {
		t.Fatal("expected summary-only plan", f.stages(t, summary.JobId))
	}
	f.run(t, "ai-summary")
	f.reconcile(t)
	got, err := f.query(t, ownerB, fileB, summary.JobId)
	if err != nil || got.Status != "succeeded" || got.ResultVersionRefs["summary"] == "" {
		t.Fatal(got, err)
	}
	if err := f.db.Exec("UPDATE ai_objects SET active_summary_id=NULL WHERE object_id=?", f.ref.ObjectId).Error; err != nil {
		t.Fatal(err)
	}
	repair := f.submit(t, f.request(t, ownerA, fileA, "repair", "all"))
	if !slices.Equal(f.stages(t, repair.JobId), []string{"summary"}) {
		t.Fatal("recent full request should only repair the missing summary", repair)
	}
	f.run(t, "ai-summary")
	f.reconcile(t)
	repaired, err := f.query(t, ownerA, fileA, repair.JobId)
	if err != nil || repaired.Status != "succeeded" || len(repaired.ResultVersionRefs) != 3 {
		t.Fatal(repaired, err)
	}

	// Once the next full build starts, missing results are determined again after it stops.
	if err := f.db.Exec("UPDATE ai_commit_receipts SET committed_at=clock_timestamp()-interval '61 seconds' WHERE object_id=?", f.ref.ObjectId).Error; err != nil {
		t.Fatal(err)
	}
	f.worker.Computer.Summary = &rejectSharedSummary{}
	failed := f.submit(t, f.request(t, ownerA, fileA, "failure"))
	f.run(t, "ai-content")
	f.run(t, "ai-content")
	f.run(t, "ai-summary")
	f.reconcile(t)
	result, err := f.query(t, ownerA, fileA, failed.JobId)
	if err != nil || result.Status != "partial_success" {
		t.Fatal(result, err)
	}
	retry := f.submit(t, f.request(t, ownerB, fileB, "retry"))
	if retry.Disposition != "accepted" || !slices.Equal(f.stages(t, retry.JobId), []string{"source", "summary", "text"}) {
		t.Fatal(retry)
	}
}

type rejectSharedSummary struct{ ai.Provider }

func (*rejectSharedSummary) Enrich(context.Context, string) (ai.Insight, error) {
	return ai.Insight{}, &ai.ParseError{Code: "fixture.rejected", Permanent: true}
}
