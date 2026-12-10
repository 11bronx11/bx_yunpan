package aigateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/cachejobs"
	"github.com/11bronx11/bx_yunpan/backend/internal/drive"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type cacheOverviewClient struct {
	pbv2.AIQueryServiceClient
	response *pbv2.OverviewResponse
	calls    int
	failed   bool
}

func (c *cacheOverviewClient) GetOverview(context.Context, *pbv2.GetOverviewRequest, ...grpc.CallOption) (*pbv2.OverviewResponse, error) {
	c.calls++
	if c.failed {
		return nil, errors.New("AI offline")
	}
	return c.response, nil
}

type cacheSQLCounter struct {
	logger.Interface
	n atomic.Int64
}

func (l *cacheSQLCounter) Trace(context.Context, time.Time, func() (string, int64), error) {
	l.n.Add(1)
}
func TestOverviewIndependentPublicationAndWarmReadsWithoutSQLOrRPC(t *testing.T) {
	if os.Getenv("TEST_REDIS_ADDR") == "" {
		t.Skip("real Redis required")
	}
	db, aiDB := testdb.Business(t), testdb.AI(t)
	owner, object := uuid.New(), uuid.New()
	if err := db.Exec("INSERT INTO users(id,username,username_normalized,password_hash) VALUES(?,?,?,'test')", owner, owner.String(), owner.String()).Error; err != nil {
		t.Fatal(err)
	}
	d := drive.NewService(db)
	if err := d.ProvisionUser(db, owner); err != nil {
		t.Fatal(err)
	}
	root, _ := d.Root(owner)
	if err := db.Exec("INSERT INTO file_objects(id,sha256,size_bytes,mime_type,bucket,object_key,status,reference_count) VALUES(?,? ,1,'text/plain','test','key','ready',1)", object, object.String()).Error; err != nil {
		t.Fatal(err)
	}
	entry, err := d.CreateFile(db, owner, root.ID, object, "document")
	if err != nil {
		t.Fatal(err)
	}
	if err := aiDB.Exec("INSERT INTO ai_objects(object_id,content_generation,content_hash,size,media_type,profile_id,profile_revision) VALUES(?,1,'hash',1,'text/plain','test','1')", object).Error; err != nil {
		t.Fatal(err)
	}
	for _, one := range []*gorm.DB{db, aiDB} {
		if err := one.Exec("UPDATE cache_domains SET conditional_enabled=true").Error; err != nil {
			t.Fatal(err)
		}
	}
	counter := &cacheSQLCounter{Interface: logger.Default.LogMode(logger.Silent)}
	db = db.Session(&gorm.Session{Logger: counter})
	client := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR")})
	defer client.Close()
	opts := readcache.Defaults()
	opts.Enabled = true
	coreCache, aiCache := readcache.New(db, client, opts), readcache.New(aiDB, client, opts)
	aiCache.DomainName = "ai"
	for _, one := range []*readcache.Cache{coreCache, aiCache} {
		if err := one.Renew(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	objectScope := readprotocol.Scope{Type: "ai", OwnerID: object, ResourceID: object}
	query := &cacheOverviewClient{}
	publishResponse := func() {
		t.Helper()
		domain, _ := aiCache.Current()
		proof, err := cachejobs.ObserveAI(aiDB, objectScope, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		query.response = &pbv2.OverviewResponse{FileId: entry.ID.String(), Summary: "published-" + proof.Revision, CacheEvidence: &pbv2.ReadCacheEvidence{Epoch: domain.Epoch.String(), Revision: proof.Revision, ObservedAt: proof.ObservedAt.Format(time.RFC3339Nano), ValidUntil: proof.ValidUntil.Format(time.RFC3339Nano), ObjectId: object.String(), ContentGeneration: "1"}}
	}
	publishResponse()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	h := &HTTP{DB: db, Enabled: true, Client: query, ScopeKey: key, ReadCache: coreCache, AICache: aiCache, Authenticate: func(c *gin.Context) { httpapi.SetPrincipalID(c, owner) }}
	router := gin.New()
	h.RegisterRoutes(router.Group("/api/v1"))
	get := func(tag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/v1/files/"+entry.ID.String()+"/ai", nil)
		req.Header.Set("X-Client-Cache-Protocol", "1")
		req.Header.Set("If-None-Match", tag)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	first := get("")
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	before := counter.n.Load()
	query.failed = true
	for range 10 {
		if r := get(first.Header().Get("ETag")); r.Code != 304 || r.Body.Len() != 0 {
			t.Fatal("I02 warm AI read failed", r.Code, r.Body.String())
		}
	}
	if counter.n.Load() != before || query.calls != 1 {
		t.Fatal("I02 warm AI used SQL or RPC", counter.n.Load()-before, query.calls)
	}
	folderBefore, _ := readversions.Observe(db, readversions.Directory(owner, root.ID), time.Minute)
	if err := aiDB.Exec("UPDATE ai_objects SET profile_revision='2' WHERE object_id=?", object).Error; err != nil {
		t.Fatal(err)
	}
	var event struct{ Payload json.RawMessage }
	aiDB.Table("ai_task_outbox").Select("payload->'nodes'->0->'input' AS payload").
		Where("payload->'nodes'->0->>'kind'='cache.ai.version.publish'").Order("seq DESC").Take(&event)
	var bundle readprotocol.Bundle
	if err := json.Unmarshal(event.Payload, &bundle); err != nil {
		t.Fatal(err)
	}
	if err := aiCache.AdvanceCommitted(context.Background(), bundle); err != nil {
		t.Fatal(err)
	}
	query.failed = false
	publishResponse()
	changed := get(first.Header().Get("ETag"))
	folderAfter, _ := readversions.Observe(db, readversions.Directory(owner, root.ID), time.Minute)
	if changed.Code != 200 || changed.Header().Get("ETag") == first.Header().Get("ETag") || folderAfter.Revision != folderBefore.Revision {
		t.Fatal("I01 AI publication changed directory or failed to invalidate", changed.Code, changed.Body.String())
	}
	// A changed profile changes the representation even while the AI revision is unchanged.
	h.Profile.ID = "different-profile"
	if r := get(changed.Header().Get("ETag")); r.Code != 200 {
		t.Fatal("I03 cross-profile reuse", r.Code)
	}
}
