package sharing

import (
	"context"
	"encoding/json"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestEmptyExpiredPageInvalidatesAtGlobalBoundaryWithoutWrites(t *testing.T) {
	if os.Getenv("TEST_REDIS_ADDR") == "" {
		t.Skip("real Redis required")
	}
	f := seedShare(t, true)
	expiry := time.Now().Add(600 * time.Millisecond)
	if _, _, err := f.s.Create(f.owner, f.file.ID, &expiry); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR")})
	defer client.Close()
	opts := readcache.Defaults()
	opts.Enabled = true
	opts.ClockMargin = time.Millisecond
	cache := readcache.New(f.db, client, opts)
	f.db.Exec("UPDATE cache_domains SET conditional_enabled=true")
	if err := cache.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	NewHTTP(f.s, nil, func(c *gin.Context) { httpapi.SetPrincipalID(c, f.owner) }).WithReadCache(readcache.NewHTTP(cache, "test-cursor")).RegisterRoutes(router.Group("/api/v1"))
	get := func(etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/shares?status=expired&limit=1", nil)
		r.Header.Set("X-Client-Cache-Protocol", "1")
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	first := get("")
	var body struct {
		Items    []json.RawMessage
		Snapshot struct {
			Boundary *time.Time `json:"next_boundary_at"`
		}
	}
	json.Unmarshal(first.Body.Bytes(), &body)
	if first.Code != 200 || len(body.Items) != 0 || body.Snapshot.Boundary == nil {
		t.Fatal("S04", first.Code, first.Body.String())
	}
	prior, err := readversions.Observe(f.db, readversions.Shares(f.owner), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if r := get(first.Header().Get("ETag")); r.Code != 304 {
		t.Fatal("S03 initial", r.Code, r.Body.String())
	}
	waitForDatabaseTime(t, f.db, expiry)
	last := get(first.Header().Get("ETag"))
	json.Unmarshal(last.Body.Bytes(), &body)
	after, err := readversions.Observe(f.db, readversions.Shares(f.owner), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if last.Code != 200 || len(body.Items) != 1 || prior.Revision != after.Revision || prior.TemporalRevision == after.TemporalRevision {
		t.Fatal("S03 boundary", last.Code, last.Body.String(), prior, after)
	}
}
