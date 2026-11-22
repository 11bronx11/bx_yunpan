package sharing

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/11bronx11/bx_yunpan/backend/internal/mutation"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestHTTPImportReceiptSurvivesSourceLifecycle(t *testing.T) {
	for _, event := range []string{"revoked", "expired", "deleted"} {
		t.Run(event, func(t *testing.T) {
			f, manager := deleteFixture(t)
			receiver, target := recipient(t, f)
			share, key, err := f.s.Create(f.owner, f.file.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, _, token, _, err := f.s.Resolve(key)
			if err != nil {
				t.Fatal(err)
			}
			m, err := mutation.New(f.db, "receipt-test")
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			auth := func(c *gin.Context) { httpapi.SetPrincipalID(c, receiver) }
			NewHTTP(f.s, nil, auth).WithMutations(m).RegisterRoutes(router.Group("/api/v1"))
			m.RegisterRoutes(router.Group("/api/v1"), auth)
			idempotency := uuid.NewString()
			send := func(key string) *httptest.ResponseRecorder {
				req := httptest.NewRequest("POST", "/api/v1/shares/"+share.ID.String()+"/import", strings.NewReader(`{"target_folder_id":"`+target.String()+`"}`))
				req.Header.Set("Idempotency-Key", key)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Share-Token", token)
				out := httptest.NewRecorder()
				router.ServeHTTP(out, req)
				return out
			}
			first := send(idempotency)
			if first.Code != 201 {
				t.Fatal(first.Code, first.Body.String())
			}
			var envelope struct {
				Result struct {
					File struct {
						ID uuid.UUID `json:"id"`
					} `json:"imported_file"`
				} `json:"result"`
			}
			if err := json.Unmarshal(first.Body.Bytes(), &envelope); err != nil || envelope.Result.File.ID == uuid.Nil {
				t.Fatal(first.Body.String(), err)
			}
			switch event {
			case "revoked":
				err = f.s.Revoke(f.owner, share.ID)
			case "expired":
				err = f.db.Exec("UPDATE shares SET expires_at=clock_timestamp()-interval '1 second' WHERE id=?", share.ID).Error
			case "deleted":
				err = manager.Delete(context.Background(), f.owner, f.file.ID, f.file.Version)
			}
			if err != nil {
				t.Fatal(err)
			}
			if replay := send(idempotency); replay.Code != 201 || !bytes.Equal(first.Body.Bytes(), replay.Body.Bytes()) {
				t.Fatal("S02 original success lost", replay.Code, replay.Body.String())
			}
			if fresh := send(uuid.NewString()); fresh.Code != 404 {
				t.Fatal("S02 new import bypassed current authorization", fresh.Code, fresh.Body.String())
			}
			req := httptest.NewRequest("GET", "/api/v1/operations/"+idempotency, nil)
			out := httptest.NewRecorder()
			router.ServeHTTP(out, req)
			if out.Code != 200 {
				t.Fatal("A02 result confirmation", out.Code, out.Body.String())
			}
			if _, err := f.s.drive.File(receiver, envelope.Result.File.ID); err != nil {
				t.Fatal("S01 recipient depends on original share", err)
			}
		})
	}
}
