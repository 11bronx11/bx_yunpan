package drive

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/storageurl"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestMediaBatchSignsOnlyMissingVisibleBytes(t *testing.T) {
	if os.Getenv("TEST_REDIS_ADDR") == "" {
		t.Skip("real Redis required")
	}
	f := newMoveFixture(t)
	variant := uuid.New()
	if err := f.db.Exec(`INSERT INTO object_variants(id,object_id,variant_type,object_key,mime_type,width,height,pipeline_version,status)
      VALUES(?,?,'thumbnail','thumbnail.jpg','image/jpeg',32,32,'thumbnail-v1','ready')`, variant, f.object).Error; err != nil {
		t.Fatal(err)
	}
	signer, err := storageurl.New("127.0.0.1:9000", "test-access", "test-secret", "us-east-1", false, "")
	if err != nil {
		t.Fatal(err)
	}
	manager := NewFileManager(f.service, nil, nil, signer, nil, time.Minute)
	client := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR")})
	defer client.Close()
	cache := readcache.New(f.db, client, readcache.Defaults())
	if err := cache.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	NewFileHTTP(manager, func(c *gin.Context) { httpapi.SetPrincipalID(c, f.ownerID) }).WithReadCache(readcache.NewHTTP(cache, "cursor-key")).RegisterRoutes(router.Group("/api/v1"))
	call := func(item mediaRequest) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"items": []mediaRequest{item}})
		req := httptest.NewRequest("POST", "/api/v1/files/media-descriptors", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var result struct{ Items []map[string]any }
		json.Unmarshal(w.Body.Bytes(), &result)
		return result.Items[0]
	}
	batch := func(items []mediaRequest) []map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"items": items})
		req := httptest.NewRequest("POST", "/api/v1/files/media-descriptors", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var result struct{ Items []map[string]any }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Items
	}

	first := call(mediaRequest{EntryID: f.file.ID, Variant: "thumbnail-v1"})
	if first["state"] != "changed" || first["url"] != nil || manager.signingCalls.Load() != 0 {
		t.Fatal("M04 descriptor eagerly signed", first)
	}
	identity := first["identity"].(string)
	cached := call(mediaRequest{EntryID: f.file.ID, Variant: "thumbnail-v1", CachedIdentity: identity, HasBytes: true, AcquireURL: true})
	if cached["state"] != "unchanged" || cached["url"] != nil || manager.signingCalls.Load() != 0 {
		t.Fatal("M05 expired URL caused signature for retained bytes", cached)
	}
	missing := call(mediaRequest{EntryID: f.file.ID, Variant: "thumbnail-v1", CachedIdentity: identity, AcquireURL: true})
	if missing["url"] == nil || manager.signingCalls.Load() != 1 {
		t.Fatal("M06 missing bytes were not signed once", missing)
	}
	reused := call(mediaRequest{EntryID: f.file.ID, Variant: "thumbnail-v1", CachedIdentity: identity, HasValidURL: true, AcquireURL: true})
	if reused["url"] != nil || manager.signingCalls.Load() != 1 {
		t.Fatal("M06 valid URL was re-signed", reused)
	}
	ids := []uuid.UUID{f.file.ID}
	identities := []string{identity}
	for _, name := range []string{"two", "three", "four"} {
		object := createMoveObject(t, f.db)
		published := uuid.New()
		if err := f.db.Exec(`INSERT INTO object_variants(id,object_id,variant_type,object_key,mime_type,width,height,pipeline_version,status)
        VALUES(?,?,'thumbnail',?,'image/jpeg',32,32,'thumbnail-v1','ready')`, published, object, published.String()+".jpg").Error; err != nil {
			t.Fatal(err)
		}
		entry, err := f.service.CreateFile(f.db, f.ownerID, f.source.ID, object, name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, entry.ID)
		identities = append(identities, call(mediaRequest{EntryID: entry.ID, Variant: "thumbnail-v1"})["identity"].(string))
	}
	mixed := batch([]mediaRequest{
		{EntryID: ids[0], Variant: "thumbnail-v1", CachedIdentity: identity, HasBytes: true, AcquireURL: true},
		{EntryID: ids[1], Variant: "thumbnail-v1", CachedIdentity: identities[1], HasValidURL: true, AcquireURL: true},
		{EntryID: ids[2], Variant: "thumbnail-v1", CachedIdentity: identities[2], AcquireURL: true},
		{EntryID: ids[3], Variant: "thumbnail-v1", CachedIdentity: "old-variant", HasBytes: true, AcquireURL: true},
	})
	if mixed[0]["url"] != nil || mixed[1]["url"] != nil || mixed[2]["url"] == nil || mixed[3]["url"] == nil || manager.signingCalls.Load() != 3 {
		t.Fatal("M06 mixed batch signed unnecessary URLs", mixed, manager.signingCalls.Load())
	}

}
