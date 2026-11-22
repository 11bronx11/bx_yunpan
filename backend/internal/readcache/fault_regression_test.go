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

func TestRestoredRedisProofCannotCrossPrincipalEpochOrTrustDeadline(t *testing.T) {
	cache := realCache(t)
	ctx := context.Background()
	domain, _ := cache.Current()
	scope := readversions.Directory(uuid.New(), uuid.New())
	key := cache.key(domain.Epoch, scope)
	t.Cleanup(func() { cache.Redis.Del(ctx, key) })
	for _, test := range []struct {
		name   string
		change func(*Record)
	}{
		{"another principal", func(r *Record) { r.Scope.OwnerID = uuid.New() }},
		{"another resource", func(r *Record) { r.Scope.ResourceID = uuid.New() }},
		{"retired epoch", func(r *Record) { r.Epoch = uuid.New() }},
		{"extended physical TTL", func(r *Record) {
			r.ValidUntil = time.Now().Add(-time.Second)
			r.UntilMS = r.ValidUntil.UnixMilli()
		}},
		{"extended proof deadline", func(r *Record) {
			r.ValidUntil = r.ObservedAt.Add(2 * cache.ProofTTL())
			r.UntilMS = r.ValidUntil.UnixMilli()
		}},
		{"future observation", func(r *Record) {
			r.ObservedAt = time.Now().Add(time.Minute)
			r.ObservedMS = r.ObservedAt.UnixMilli()
			r.ValidUntil = r.ObservedAt.Add(cache.ProofTTL())
			r.UntilMS = r.ValidUntil.UnixMilli()
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := evidence(scope, "9007199254740993")
			r := Record{Evidence: e, Epoch: domain.Epoch, ObservedMS: e.ObservedAt.UnixMilli(), UntilMS: e.ValidUntil.UnixMilli()}
			test.change(&r)
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if err := cache.Redis.Set(ctx, key, data, time.Hour).Err(); err != nil {
				t.Fatal(err)
			}
			if _, trusted := cache.Get(ctx, domain.Epoch, scope); trusted {
				t.Fatal("restored or misplaced evidence became trusted")
			}
		})
	}
}

func TestHTTPMinimumConflictAndPrincipalIsolationNeverConfirmOldBody(t *testing.T) {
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
	domain, _ := cache.Current()
	t.Cleanup(func() { cache.Redis.Del(context.Background(), cache.key(domain.Epoch, scope)) })
	h := NewHTTP(cache, "regression")
	router := gin.New()
	router.GET("/snapshot", func(c *gin.Context) {
		requestScope := scope
		if c.Query("principal") == "other" {
			requestScope.OwnerID = uuid.New()
		}
		h.Read(c, requestScope, "directory", func(_ context.Context, tx *gorm.DB, _ readversions.Domain) (Snapshot, error) {
			e, err := readversions.Observe(tx, requestScope, time.Minute)
			return Snapshot{Evidence: e, Body: map[string]string{"revision": e.Revision}}, err
		})
	})
	get := func(path, tag, protocol, floor string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("If-None-Match", tag)
		req.Header.Set("X-Client-Cache-Protocol", protocol)
		req.Header.Set("X-Cache-Epoch", domain.Epoch.String())
		req.Header.Set("X-Min-Scope-Revision", floor)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	first := get("/snapshot", "", "1", "")
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	tag := first.Header().Get("ETag")
	for _, test := range []struct {
		name, path, protocol, minimum string
		status                        int
	}{
		{"warm representation", "/snapshot", "1", "1", 304},
		{"legacy client", "/snapshot", "", "", 200},
		{"future minimum", "/snapshot", "1", "9223372036854775807", 409},
		{"invalid minimum", "/snapshot", "1", "01", 422},
		{"different principal", "/snapshot?principal=other", "1", "", 404},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := get(test.path, tag, test.protocol, test.minimum)
			if out.Code != test.status {
				t.Fatalf("status=%d want=%d body=%s", out.Code, test.status, out.Body.String())
			}
		})
	}
}
