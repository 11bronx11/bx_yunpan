package readcache

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestHTTPRedisFailureBudgetLeaseAndEpochRecovery(t *testing.T) {
	cache := realCache(t)
	cache.DB = testdb.Business(t)
	cache.Options.Enabled = true
	owner, folder := uuid.New(), uuid.New()
	scope := readversions.Directory(owner, folder)
	if err := readversions.EnsureFolder(cache.DB, owner, folder); err != nil {
		t.Fatal(err)
	}
	if err := cache.DB.Exec("UPDATE cache_domains SET conditional_enabled=true").Error; err != nil {
		t.Fatal(err)
	}
	if err := cache.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	reader := NewHTTP(cache, "test")
	router := gin.New()
	loads := 0
	router.GET("/snapshot", func(c *gin.Context) {
		reader.Read(c, scope, "test", func(_ context.Context, tx *gorm.DB, _ readversions.Domain) (Snapshot, error) {
			loads++
			e, err := readversions.Observe(tx, scope, time.Minute)
			return Snapshot{Body: map[string]string{"revision": e.Revision}, Evidence: e}, err
		})
	})
	get := func(etag, epoch, minimum string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/snapshot", nil)
		req.Header.Set("X-Client-Cache-Protocol", "1")
		req.Header.Set("If-None-Match", etag)
		req.Header.Set("X-Cache-Epoch", epoch)
		req.Header.Set("X-Min-Scope-Revision", minimum)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	first := get("", "", "")
	tag := first.Header().Get("ETag")
	oldEpoch := first.Header().Get("X-Cache-Epoch")
	if first.Code != 200 || get(tag, oldEpoch, "").Code != 304 || loads != 1 {
		t.Fatal("initial warm path", first.Code, loads)
	}
	d, _ := cache.Current()
	cache.state.Store(&controlState{domain: d, deadline: time.Now().Add(-time.Second)})
	if result := get(tag, oldEpoch, ""); result.Code != 200 {
		t.Fatal("R09 expired control lease confirmed old record", result.Code)
	}
	next := uuid.New()
	if err := cache.DB.Exec("UPDATE cache_domains SET epoch=?,conditional_enabled=false", next).Error; err != nil {
		t.Fatal(err)
	}
	if err := cache.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	rotated := get(tag, oldEpoch, "9223372036854775807")
	if rotated.Code != 200 || rotated.Header().Get("X-Cache-Epoch") != next.String() {
		t.Fatal("R10 old minimum contaminated restored epoch", rotated.Code, rotated.Body.String())
	}
	if result := get(rotated.Header().Get("ETag"), next.String(), ""); result.Code != 200 {
		t.Fatal("P6 disable did not fall back to PG", result.Code)
	}
	cache.Redis.Close()
	if result := get(rotated.Header().Get("ETag"), next.String(), ""); result.Code != 200 {
		t.Fatal("R07 Redis failure did not return authoritative content", result.Code, result.Body.String())
	}
	release := make([]func(), 0, cap(cache.fallback))
	for range cap(cache.fallback) {
		done, err := cache.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		release = append(release, done)
	}
	before := loads
	blocked := get(tag, oldEpoch, "")
	for _, done := range release {
		done()
	}
	if blocked.Code != 503 || blocked.Header().Get("Retry-After") != "1" || loads != before {
		t.Fatal("R07 overloaded fallback executed SQL or false304", blocked.Code, loads, before)
	}
	var body map[string]string
	if json.Unmarshal(rotated.Body.Bytes(), &body) != nil || body["revision"] != "1" {
		t.Fatal(rotated.Body.String())
	}
}
