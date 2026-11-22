package drive

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/mutation"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type sqlCounter struct {
	logger.Interface
	n atomic.Int64
}

func (l *sqlCounter) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	l.n.Add(1)
}
func TestTwoAPIConditionalReadsHaveNoSQLAndMutationReplay(t *testing.T) {
	if os.Getenv("TEST_REDIS_ADDR") == "" {
		t.Skip("real Redis required")
	}
	db := testdb.Business(t)
	owner := uuid.New()
	service := NewService(db)
	if err := db.Exec("INSERT INTO users(id,username,username_normalized,password_hash) VALUES(?,?,?,'test')", owner, owner.String(), owner.String()).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.ProvisionUser(db, owner); err != nil {
		t.Fatal(err)
	}
	root, err := service.Root(owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE cache_domains SET conditional_enabled=true").Error; err != nil {
		t.Fatal(err)
	}
	counter := &sqlCounter{Interface: logger.Default.LogMode(logger.Silent)}
	db = db.Session(&gorm.Session{Logger: counter})
	service = NewService(db)
	redisClient := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR")})
	defer redisClient.Close()
	opts := readcache.Defaults()
	opts.Enabled = true
	cache := readcache.New(db, redisClient, opts)
	if err := cache.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, err := mutation.New(db, "test-purpose-specific-root-key")
	if err != nil {
		t.Fatal(err)
	}
	m.AfterCommit = func(c *gin.Context, b readversions.Bundle) { cache.Sync(c.Request.Context(), b) }
	makeServer := func() *httptest.Server {
		router := gin.New()
		auth := func(c *gin.Context) { httpapi.SetPrincipalID(c, owner) }
		NewHTTP(service, auth).WithReadCache(readcache.NewHTTP(cache, "cursor-test-key")).WithMutations(m).RegisterRoutes(router.Group("/api/v1"))
		m.RegisterRoutes(router.Group("/api/v1"), auth)
		return httptest.NewServer(router)
	}
	writer, reader := makeServer(), makeServer()
	defer writer.Close()
	defer reader.Close()
	get := func(etag, minimum string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", reader.URL+"/api/v1/folders/"+root.ID.String()+"/children", nil)
		req.Header.Set("X-Client-Cache-Protocol", "1")
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if minimum != "" {
			d, _ := cache.Current()
			req.Header.Set("X-Cache-Epoch", d.Epoch.String())
			req.Header.Set("X-Min-Scope-Revision", minimum)
		}
		r, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	first := get("", "")
	io.Copy(io.Discard, first.Body)
	first.Body.Close()
	if first.StatusCode != 200 {
		t.Fatal(first.Status)
	}
	etag := first.Header.Get("ETag")
	domain, _ := cache.Current()
	redisKey := "bx:read:v1:" + domain.Epoch.String() + ":directory:{" + owner.String() + ":" + root.ID.String() + "}"
	oldRecord, err := redisClient.Get(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatal(err)
	}
	before := counter.n.Load()
	for range 12 {
		r := get(`"other", `+etag, "")
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 304 || len(body) != 0 {
			t.Fatalf("H01/H03: status=%d body=%s", r.StatusCode, body)
		}
	}
	if counter.n.Load() != before {
		t.Fatalf("H03 SQL=%d", counter.n.Load()-before)
	}
	key := uuid.NewString()
	body := []byte(`{"parent_id":"` + root.ID.String() + `","name":"one"}`)
	write := func(payload []byte) (int, []byte) {
		req, _ := http.NewRequest("POST", writer.URL+"/api/v1/folders", bytes.NewReader(payload))
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("X-Client-Cache-Protocol", "1")
		req.Header.Set("Content-Type", "application/json")
		r, e := http.DefaultClient.Do(req)
		if e != nil {
			return 0, []byte(e.Error())
		}
		defer r.Body.Close()
		data, _ := io.ReadAll(r.Body)
		return r.StatusCode, data
	}
	var wg sync.WaitGroup
	results := make(chan []byte, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, b := write(body)
			if status != 201 {
				t.Errorf("A01 status=%d body=%s", status, b)
			}
			results <- b
		}()
	}
	wg.Wait()
	close(results)
	original := []byte(nil)
	for result := range results {
		if original == nil {
			original = result
		} else if !bytes.Equal(original, result) {
			t.Fatal("A01 replay changed response")
		}
	}
	var envelope struct {
		Affected []struct{ Type, Revision string } `json:"affected_scopes"`
		Result   struct{ ID uuid.UUID }            `json:"result"`
	}
	if err := json.Unmarshal(original, &envelope); err != nil {
		t.Fatal(err)
	}
	minimum := ""
	for _, s := range envelope.Affected {
		if s.Type == "directory" {
			minimum = s.Revision
		}
	}
	// Restore a bounded OLD Redis proof: the write barrier must still bypass it.
	if err := redisClient.Set(context.Background(), redisKey, oldRecord, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	stale := get(etag, minimum)
	payload, _ := io.ReadAll(stale.Body)
	stale.Body.Close()
	if stale.StatusCode != 200 || !strings.Contains(string(payload), "one") {
		t.Fatalf("H04 %d %s", stale.StatusCode, payload)
	}
	if status, _ := write([]byte(strings.Replace(string(body), "one", "two", 1))); status != 409 {
		t.Fatal("A03", status)
	}
	// D04: a distinct operation rejected by a real name constraint leaves no
	// version, receipt or projection event behind.
	var receiptsBefore, eventsBefore int64
	db.Table("client_mutation_receipts").Count(&receiptsBefore)
	db.Table("outbox_events").Count(&eventsBefore)
	proofBefore, _ := readversions.Observe(db, readversions.Directory(owner, root.ID), time.Minute)
	originalKey := key
	key = uuid.NewString()
	if status, _ := write(body); status != 409 {
		t.Fatal("D04 name conflict", status)
	}
	key = originalKey
	var receiptsAfter, eventsAfter int64
	db.Table("client_mutation_receipts").Count(&receiptsAfter)
	db.Table("outbox_events").Count(&eventsAfter)
	proofAfter, _ := readversions.Observe(db, readversions.Directory(owner, root.ID), time.Minute)
	if receiptsBefore != receiptsAfter || eventsBefore != eventsAfter || proofBefore.Revision != proofAfter.Revision {
		t.Fatal("D04 partial rejected mutation escaped")
	}
	if err := service.Delete(owner, envelope.Result.ID, 1); err != nil {
		t.Fatal(err)
	}
	status, replayed := write(body)
	if status != 201 || !bytes.Equal(original, replayed) {
		t.Fatal("A04 replay after deletion", status, string(replayed))
	}
	var count int64
	db.Table("folders").Where("id=? AND deleted_at IS NULL", envelope.Result.ID).Count(&count)
	if count != 0 {
		t.Fatal("A04 resource resurrected")
	}
}

func TestConcurrentOppositeMovesAndSnapshotInterleaving(t *testing.T) {
	db := testdb.Business(t)
	owner := uuid.New()
	if err := db.Exec("INSERT INTO users(id,username,username_normalized,password_hash) VALUES(?,?,?,'test')", owner, owner.String(), owner.String()).Error; err != nil {
		t.Fatal(err)
	}
	service := NewService(db)
	if err := service.ProvisionUser(db, owner); err != nil {
		t.Fatal(err)
	}
	root, _ := service.Root(owner)
	a, err := service.Create(owner, root.ID, "a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := service.Create(owner, root.ID, "b")
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.CreateFile(db, owner, a.ID, createMoveObject(t, db), "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.CreateFile(db, owner, b.ID, createMoveObject(t, db), "second")
	if err != nil {
		t.Fatal(err)
	}
	priorA, _ := readversions.Observe(db, readversions.Directory(owner, a.ID), time.Minute)
	priorB, _ := readversions.Observe(db, readversions.Directory(owner, b.ID), time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() { <-start; _, e := service.MoveFileWithContext(ctx, owner, first.ID, b.ID, 1); done <- e }()
	go func() { <-start; _, e := service.MoveFileWithContext(ctx, owner, second.ID, a.ID, 1); done <- e }()
	close(start)
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal("D03", e)
		}
	}
	afterA, _ := readversions.Observe(db, readversions.Directory(owner, a.ID), time.Minute)
	afterB, _ := readversions.Observe(db, readversions.Directory(owner, b.ID), time.Minute)
	if afterA.Revision != addRevision(priorA.Revision, 2) || afterB.Revision != addRevision(priorB.Revision, 2) {
		t.Fatal("D03 lost directory effects", priorA, priorB, afterA, afterB)
	}
	// Freeze an actual children read between its revision query and body query.
	// The concurrent committed rename must be visible in neither part of this RR snapshot.
	snapshot := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	defer snapshot.Rollback()
	evidence, e := readversions.Observe(snapshot, readversions.Directory(owner, a.ID), time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := service.RenameFile(owner, second.ID, 2, "renamed"); e != nil {
		t.Fatal(e)
	}
	items, e := NewService(snapshot).loadChildrenPage(context.Background(), owner, a.ID, nil, 50, "name_asc")
	if e != nil || len(items) != 1 || items[0].file.Name != "second" {
		t.Fatal("H05 mixed snapshot body", items, e)
	}
	repeated, e := readversions.Observe(snapshot, readversions.Directory(owner, a.ID), time.Minute)
	if e != nil || repeated.Revision != evidence.Revision {
		t.Fatal("H05 relabelled old body", repeated, e)
	}
	current, _ := readversions.Observe(db, readversions.Directory(owner, a.ID), time.Minute)
	if current.Revision != addRevision(evidence.Revision, 1) {
		t.Fatal("H05 writer failed to advance", current)
	}
}
func addRevision(raw string, n int64) string {
	v, _ := strconv.ParseInt(raw, 10, 64)
	return strconv.FormatInt(v+n, 10)
}

func TestDirectoryNodeChangesPreserveItsChildrenRevision(t *testing.T) {
	f := newMoveFixture(t)
	scope := readversions.Directory(f.ownerID, f.source.ID)
	initial, err := readversions.Observe(f.db, scope, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	treeBefore, err := readversions.Observe(f.db, readversions.Tree(f.ownerID), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := f.service.Rename(f.ownerID, f.source.ID, 1, "renamed-directory")
	if err != nil {
		t.Fatal(err)
	}
	afterRename, err := readversions.Observe(f.db, scope, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Move(f.ownerID, f.source.ID, f.target.ID, renamed.Version); err != nil {
		t.Fatal(err)
	}
	afterMove, err := readversions.Observe(f.db, scope, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	treeAfter, err := readversions.Observe(f.db, readversions.Tree(f.ownerID), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Revision != afterRename.Revision || initial.Revision != afterMove.Revision || treeAfter.Revision != addRevision(treeBefore.Revision, 2) {
		t.Fatal("D06 propagated node changes into child content", initial, afterRename, afterMove, treeBefore, treeAfter)
	}
}
