package mutation

import (
	"bytes"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSensitiveReceiptReplayAndExpiredBarrier(t *testing.T) {
	db := testdb.Business(t)
	owner := uuid.New()
	m, err := New(db, "test-receipt-key")
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Use(func(c *gin.Context) { httpapi.SetPrincipalID(c, owner) })
	calls := 0
	router.POST("/share", m.Wrap(func(c *gin.Context) { calls++; c.JSON(201, gin.H{"share_key": "secret-create-result"}) }, true))
	send := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/share", strings.NewReader(`{"file_id":"x"}`))
		r.Header.Set("Idempotency-Key", "same-key")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	first := send()
	second := send()
	if first.Code != 201 || !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) || calls != 1 {
		t.Fatal(first.Code, second.Code, calls, first.Body.String(), second.Body.String())
	}
	var receipt Receipt
	if err := db.First(&receipt).Error; err != nil {
		t.Fatal(err)
	}
	if len(receipt.Result) > 0 || bytes.Contains(receipt.SensitiveResultCiphertext, []byte("secret-create-result")) {
		t.Fatal("S07 secret persisted in plaintext")
	}
	rotated, err := New(db, "rotated-receipt-root", "test-receipt-key")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := rotated.payload(receipt)
	if err != nil || !bytes.Equal(decoded, first.Body.Bytes()) {
		t.Fatal("receipt root rotation lost an unexpired creation result", err)
	}
	if err := db.Exec("UPDATE client_mutation_receipts SET expires_at=clock_timestamp()-interval '1 second'").Error; err != nil {
		t.Fatal(err)
	}
	if err := Maintain(httptest.NewRequest("GET", "/", nil).Context(), db, 1); err != nil {
		t.Fatal(err)
	}
	var payloads int64
	db.Table("client_mutation_receipts").Where("result IS NOT NULL OR sensitive_result_ciphertext IS NOT NULL").Count(&payloads)
	if payloads != 0 {
		t.Fatal("expired sensitive payload retained")
	}
	if expired := send(); expired.Code != 410 || calls != 1 {
		t.Fatal("A05 expired key executed again", expired.Code, calls)
	}
}
