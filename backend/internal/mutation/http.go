// Package mutation coordinates HTTP writes with durable, owner-isolated
// receipts. Response buffering prevents success from escaping before COMMIT.
package mutation

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var ErrConflict = errors.New("idempotency key request mismatch")
var ErrExpired = errors.New("mutation result payload expired")
var rejected = errors.New("domain request rejected")

type Receipt struct {
	OwnerID                   uuid.UUID
	IdempotencyKey            string
	Action                    string
	RequestDigest             string
	OperationID               uuid.UUID
	Result                    datatypes.JSON
	AffectedVersions          datatypes.JSON
	SensitiveResultCiphertext []byte
	ResponseStatus            int
	Epoch                     uuid.UUID
	CreatedAt                 time.Time
	ExpiresAt                 time.Time
}

func (Receipt) TableName() string { return "client_mutation_receipts" }

type Coordinator struct {
	DB          *gorm.DB
	aead        cipher.AEAD
	keyID       []byte
	decryptors  map[string]cipher.AEAD
	AfterCommit func(*gin.Context, readversions.Bundle)
}

func New(db *gorm.DB, secret string, previous ...string) (*Coordinator, error) {
	if secret == "" {
		return nil, errors.New("mutation receipt encryption key required")
	}
	m := &Coordinator{DB: db, decryptors: map[string]cipher.AEAD{}}
	for index, root := range append([]string{secret}, previous...) {
		if root == "" {
			continue
		}
		key, err := hkdf.Key(sha256.New, []byte(root), nil, "bx/client-mutation-receipt/aead/v1", 32)
		if err != nil {
			return nil, err
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		id := sha256.Sum256(key)
		keyID := append([]byte(nil), id[:8]...)
		m.decryptors[string(keyID)] = aead
		if index == 0 {
			m.aead = aead
			m.keyID = keyID
		}
	}
	return m, nil
}

type responseBuffer struct {
	gin.ResponseWriter
	body   bytes.Buffer
	status int
}

func (w *responseBuffer) WriteHeader(s int) { w.status = s }
func (w *responseBuffer) WriteHeaderNow()   {}
func (w *responseBuffer) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.body.Write(b)
}
func (w *responseBuffer) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *responseBuffer) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *responseBuffer) Size() int     { return w.body.Len() }
func (w *responseBuffer) Written() bool { return w.status != 0 }

// Fingerprint decodes numbers without a float64 round trip and omits only
// transient authorization fields. Resource, action and If-Match are bound.
func Fingerprint(action, path, condition string, body []byte) (string, error) {
	var canonical any
	if len(bytes.TrimSpace(body)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if err := decoder.Decode(&canonical); err != nil {
			return "", err
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return "", errors.New("multiple request bodies")
		}
		if obj, ok := canonical.(map[string]any); ok {
			delete(obj, "access_token")
			delete(obj, "share_access_token")
		}
	}
	data, err := json.Marshal([]any{action, path, condition, canonical})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
func validKey(k string) bool {
	if len(k) < 1 || len(k) > 128 {
		return false
	}
	for _, c := range k {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}
func (m *Coordinator) Wrap(handler gin.HandlerFunc, sensitive bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		key := c.GetHeader("Idempotency-Key")
		if !validKey(key) {
			writeError(c, 422, "mutation.invalid_key")
			return
		}
		owner, ok := httpapi.PrincipalID(c)
		if !ok {
			writeError(c, 401, "auth.unauthorized")
			return
		}
		data, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20+1))
		if err != nil || len(data) > 1<<20 {
			writeError(c, 422, "mutation.invalid_request")
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(data))
		action := c.Request.Method + " " + c.FullPath()
		digest, err := Fingerprint(action, c.Request.URL.Path, c.GetHeader("If-Match"), data)
		if err != nil {
			writeError(c, 422, "mutation.invalid_request")
			return
		}
		original := c.Writer
		defer func() { c.Writer = original }()
		buffer := &responseBuffer{ResponseWriter: original}
		var record Receipt
		var bundle readversions.Bundle
		var response []byte
		var committed []func()
		err = readversions.Transaction(m.DB.WithContext(c.Request.Context()), func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout='2s'; SET LOCAL statement_timeout='10s'").Error; err != nil {
				return err
			}
			if err := dblock.Transaction(tx, "client-mutation:"+owner.String()+":"+key); err != nil {
				return err
			}
			q := tx.Where("owner_id=? AND idempotency_key=?", owner, key).Find(&record)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected > 0 {
				if record.RequestDigest != digest || record.Action != action {
					return ErrConflict
				}
				var e error
				response, e = m.payload(record)
				return e
			}
			operationID := uuid.New()
			readversions.Operation(tx, operationID)
			c.Writer = buffer
			request := c.Request
			c.Request = request.WithContext(context.WithValue(tx.Statement.Context, afterCommitKey{}, &committed))
			handler(c)
			c.Request = request
			c.Writer = original
			if buffer.Status() < 200 || buffer.Status() >= 300 {
				return rejected
			}
			record = Receipt{OwnerID: owner, IdempotencyKey: key, Action: action, RequestDigest: digest, OperationID: operationID, ResponseStatus: buffer.Status()}
			if record.ResponseStatus == 204 {
				record.ResponseStatus = 200
			}
			return readversions.After(tx, func(tx *gorm.DB, b readversions.Bundle) error {
				bundle = b
				domain, e := readversions.CurrentDomain(tx)
				if e != nil {
					return e
				}
				record.Epoch = domain.Epoch
				var now time.Time
				if e := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; e != nil {
					return e
				}
				record.CreatedAt = now
				record.ExpiresAt = now.Add(7 * 24 * time.Hour)
				scopes, _ := json.Marshal(b.Scopes)
				if len(b.Scopes) == 0 {
					scopes = []byte(`[]`)
				}
				record.AffectedVersions = scopes
				var result any = map[string]any{}
				if buffer.body.Len() > 0 {
					d := json.NewDecoder(bytes.NewReader(buffer.body.Bytes()))
					d.UseNumber()
					if e := d.Decode(&result); e != nil {
						return e
					}
				}
				response, e = json.Marshal(gin.H{"operation_id": record.OperationID, "result": result, "affected_scopes": json.RawMessage(scopes), "epoch": record.Epoch, "receipt_expires_at": record.ExpiresAt})
				if e != nil {
					return e
				}
				var canonical any
				decoder := json.NewDecoder(bytes.NewReader(response))
				decoder.UseNumber()
				if e := decoder.Decode(&canonical); e != nil {
					return e
				}
				response, e = json.Marshal(canonical)
				if e != nil {
					return e
				}
				if sensitive {
					nonce := make([]byte, m.aead.NonceSize())
					if _, e := rand.Read(nonce); e != nil {
						return e
					}
					record.SensitiveResultCiphertext = append(append([]byte(nil), m.keyID...), m.aead.Seal(nonce, nonce, response, []byte(owner.String()+":"+key+":"+digest))...)
				} else {
					record.Result = response
				}
				return tx.Create(&record).Error
			})
		})
		c.Writer = original
		if errors.Is(err, rejected) {
			original.WriteHeader(buffer.Status())
			_, _ = original.Write(buffer.body.Bytes())
			return
		}
		if errors.Is(err, ErrConflict) {
			writeError(c, 409, "mutation.key_conflict")
			return
		}
		if errors.Is(err, ErrExpired) {
			writeError(c, 410, "mutation.receipt_expired")
			return
		}
		if err != nil {
			writeError(c, 503, "mutation.unavailable")
			return
		}
		for _, callback := range committed {
			callback()
		}
		if m.AfterCommit != nil && len(bundle.Scopes) > 0 {
			m.AfterCommit(c, bundle)
		}
		c.Data(record.ResponseStatus, "application/json; charset=utf-8", response)
	}
}
func (m *Coordinator) payload(r Receipt) ([]byte, error) {
	if !time.Now().Before(r.ExpiresAt) {
		return nil, ErrExpired
	}
	if len(r.SensitiveResultCiphertext) > 0 {
		if len(r.SensitiveResultCiphertext) < 8 {
			return nil, errors.New("corrupt encrypted receipt")
		}
		aead := m.decryptors[string(r.SensitiveResultCiphertext[:8])]
		if aead == nil {
			return nil, errors.New("receipt decryption key unavailable")
		}
		data := r.SensitiveResultCiphertext[8:]
		n := aead.NonceSize()
		if len(data) < n {
			return nil, errors.New("corrupt encrypted receipt")
		}
		return aead.Open(nil, data[:n], data[n:], []byte(r.OwnerID.String()+":"+r.IdempotencyKey+":"+r.RequestDigest))
	}
	if len(r.Result) == 0 {
		return nil, ErrExpired
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(r.Result))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}
func writeError(c *gin.Context, status int, code string) {
	c.JSON(status, httpapi.ErrorEnvelope(c, code, strings.ReplaceAll(code, ".", " ")))
}
func (m *Coordinator) RegisterRoutes(v1 *gin.RouterGroup, authenticate gin.HandlerFunc) {
	v1.GET("/operations/:idempotencyKey", authenticate, func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		owner, _ := httpapi.PrincipalID(c)
		var r Receipt
		q := m.DB.WithContext(c.Request.Context()).Where("owner_id=? AND idempotency_key=?", owner, c.Param("idempotencyKey")).Find(&r)
		if q.Error != nil {
			writeError(c, 503, "mutation.unavailable")
			return
		}
		if q.RowsAffected == 0 {
			writeError(c, 404, "mutation.not_observed")
			return
		}
		data, e := m.payload(r)
		if errors.Is(e, ErrExpired) {
			writeError(c, 410, "mutation.receipt_expired")
			return
		}
		if e != nil {
			writeError(c, 503, "mutation.unavailable")
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", data)
	})
}

type afterCommitKey struct{}

// AfterCommit registers an effect for a mutation whose success is buffered.
func AfterCommit(ctx context.Context, fn func()) {
	if callbacks, ok := ctx.Value(afterCommitKey{}).(*[]func()); ok {
		*callbacks = append(*callbacks, fn)
		return
	}
	fn()
}
