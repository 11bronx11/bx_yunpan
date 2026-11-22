package readcache

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Cursor struct {
	Protocol int                `json:"protocol"`
	Epoch    uuid.UUID          `json:"epoch"`
	Scope    readprotocol.Scope `json:"scope"`
	Revision string             `json:"revision"`
	Temporal string             `json:"temporal,omitempty"`
	Query    string             `json:"query"`
	Anchor   json.RawMessage    `json:"anchor"`
}
type HTTP struct {
	Cache  *Cache
	secret []byte
}

func NewHTTP(cache *Cache, secret string) *HTTP { return &HTTP{Cache: cache, secret: []byte(secret)} }
func (h *HTTP) Encode(cursor Cursor) string {
	data, _ := json.Marshal(cursor)
	raw := base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, h.secret)
	mac.Write([]byte("read-cursor-v1:" + raw))
	return raw + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (h *HTTP) Decode(raw string) (Cursor, error) {
	var cursor Cursor
	if len(raw) > 4096 {
		return cursor, errors.New("invalid cursor")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return cursor, errors.New("invalid cursor")
	}
	sig, e := base64.RawURLEncoding.DecodeString(parts[1])
	mac := hmac.New(sha256.New, h.secret)
	mac.Write([]byte("read-cursor-v1:" + parts[0]))
	data, d := base64.RawURLEncoding.DecodeString(parts[0])
	if e != nil || d != nil || !hmac.Equal(sig, mac.Sum(nil)) || json.Unmarshal(data, &cursor) != nil || cursor.Protocol != 1 || !cursor.Scope.Valid() || !readprotocol.Revision(cursor.Revision) {
		return cursor, errors.New("invalid cursor")
	}
	return cursor, nil
}
func ETag(epoch uuid.UUID, e readprotocol.Evidence, query string) string {
	data, _ := json.Marshal([]any{1, "projection-1", epoch, e.Scope, e.Revision, e.TemporalRevision, e.Identity, query})
	sum := sha256.Sum256(data)
	return `W/"read1-` + base64.RawURLEncoding.EncodeToString(sum[:]) + `"`
}

// Match parses the entity-tag grammar, including commas inside opaque tags.
// A malformed field never confirms a representation.
func Match(header, etag string) bool {
	normalize := func(s string) string { return strings.TrimPrefix(s, "W/") }
	target := normalize(etag)
	if strings.TrimSpace(header) == "*" {
		return true
	}
	matched := false
	for len(header) > 0 {
		header = strings.TrimLeft(header, " \t")
		if strings.HasPrefix(header, "W/") {
			header = header[2:]
		}
		if len(header) == 0 || header[0] != '"' {
			return false
		}
		end := 1
		for end < len(header) && header[end] != '"' {
			if header[end] < 0x21 || header[end] == 0x7f {
				return false
			}
			end++
		}
		if end == len(header) {
			return false
		}
		if header[:end+1] == target {
			matched = true
		}
		header = strings.TrimLeft(header[end+1:], " \t")
		if header == "" {
			break
		}
		if header[0] != ',' {
			return false
		}
		header = header[1:]
		if strings.TrimSpace(header) == "" {
			return false
		}
	}
	return matched
}

type Snapshot struct {
	Body     any
	Evidence readprotocol.Evidence
}
type Loader func(context.Context, *gorm.DB, readversions.Domain) (Snapshot, error)

// Read performs no SQL on the trusted conditional branch. The callback is only
// invoked for an actual content load in a short repeatable-read transaction.
func (h *HTTP) Read(c *gin.Context, scope readprotocol.Scope, query string, load Loader, guards ...readprotocol.Scope) {
	cache := h.Cache
	cache.count(scope.Type, "request")
	ctx, cancelRequest := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancelRequest()
	domain, lease := cache.Current()
	epochHeader := c.GetHeader("X-Cache-Epoch")
	minimum := c.GetHeader("X-Min-Scope-Revision")
	if minimum != "" && !readprotocol.Revision(minimum) {
		c.JSON(422, httpapi.ErrorEnvelope(c, "cache.invalid_minimum", "invalid minimum scope revision"))
		return
	}
	if epochHeader != "" && epochHeader != domain.Epoch.String() {
		cache.count(scope.Type, "epoch_changed")
	}
	if epochHeader != domain.Epoch.String() {
		minimum = ""
	}
	bounded, cancel := cache.budget(ctx)
	record, hit := cache.Get(bounded, domain.Epoch, scope)
	guardNonces := map[readprotocol.Scope]string{}
	guardProofs := map[readprotocol.Scope]readprotocol.Evidence{}
	guardsReady := true
	for _, guard := range guards {
		r, ok := cache.Get(bounded, domain.Epoch, guard)
		if !ok || r.State != "readable" {
			guardsReady = false
			guardNonces[guard], _ = cache.BeginFill(bounded, domain.Epoch, guard)
		}
	}
	if value, ok := c.Get("read-cache-cursor"); ok && hit {
		cursor := value.(Cursor)
		if cursor.Epoch != domain.Epoch || cursor.Revision != record.Revision || cursor.Temporal != record.TemporalRevision {
			cancel()
			code := "drive.cursor_stale"
			if scope.Type == "shares" {
				code = "share.cursor_stale"
			}
			c.JSON(409, httpapi.ErrorEnvelope(c, code, "snapshot changed; restart pagination"))
			return
		}
	}
	if c.GetHeader("X-Client-Cache-Protocol") == "1" && cache.Options.Enabled && lease && domain.ConditionalEnabled && hit && guardsReady && record.State == "readable" && (minimum == "" || readprotocol.Compare(record.Revision, minimum) >= 0) && Match(c.GetHeader("If-None-Match"), ETag(domain.Epoch, record.Evidence, query)) {
		// Recheck the local lease immediately before emitting confirmation.
		latest, valid := cache.Current()
		if valid && latest.Epoch == domain.Epoch && latest.ConditionalEnabled {
			cancel()
			headers(c, domain.Epoch, record.Evidence, query)
			cache.count(scope.Type, "not_modified")
			c.Status(http.StatusNotModified)
			return
		}
	}
	if hit && minimum != "" && readprotocol.Compare(record.Revision, minimum) < 0 {
		cache.count(scope.Type, "minimum_not_met")
	}
	if hit && c.GetHeader("If-None-Match") != "" {
		cache.count(scope.Type, "changed")
	}
	nonce := ""
	if lease {
		nonce, _ = cache.BeginObservation(bounded, domain.Epoch, scope)
	}
	cancel()
	cache.count(scope.Type, "snapshot")
	type loaded struct {
		snapshot Snapshot
		domain   readversions.Domain
		guards   map[readprotocol.Scope]readprotocol.Evidence
	}
	groupKey := domain.Epoch.String() + "/" + scope.Key() + "/" + query + "/" + minimum + "/" + epochHeader
	result := cache.snapshots.DoChan(groupKey, func() (any, error) {
		live, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		release, err := cache.Acquire(live)
		if err != nil {
			return nil, err
		}
		defer release()
		started := time.Now()
		defer func() {
			if cache.metrics != nil {
				cache.metrics.snapshot.Observe(time.Since(started).Seconds())
			}
		}()
		output := loaded{guards: map[readprotocol.Scope]readprotocol.Evidence{}}
		err = cache.DB.WithContext(live).Transaction(func(tx *gorm.DB) error {
			d, e := readversions.CurrentDomain(tx)
			if e != nil {
				return e
			}
			output.domain = d
			tx = readversions.Snapshot(tx, d.ObservedAt)
			for _, guard := range guards {
				proof, e := readversions.Observe(tx, guard, cache.ProofTTL())
				if e != nil {
					return e
				}
				if proof.State != "readable" {
					return gorm.ErrRecordNotFound
				}
				output.guards[guard] = proof
			}
			output.snapshot, e = load(live, tx, d)
			if e != nil {
				return e
			}
			if epochHeader == d.Epoch.String() && minimum != "" && readprotocol.Compare(output.snapshot.Evidence.Revision, minimum) < 0 {
				return errors.New("cache.minimum_not_met")
			}
			return nil
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		return output, err
	})
	var snapshot Snapshot
	var err error
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case returned := <-result:
		err = returned.Err
		if err == nil {
			value := returned.Val.(loaded)
			snapshot = value.snapshot
			domain = value.domain
			guardProofs = value.guards
		}
	}
	if err != nil {
		status, code := 503, "cache.unavailable"
		if errors.Is(err, ErrUnavailable) {
			cache.count(scope.Type, "overloaded")
			c.Header("Retry-After", "1")
			code = "cache.overloaded"
		} else if errors.Is(err, gorm.ErrRecordNotFound) {
			status, code = 404, "drive.not_found"
		} else if strings.Contains(err.Error(), "invalid_cursor") {
			status, code = 422, "drive.invalid_cursor"
		} else if strings.Contains(err.Error(), "cursor_stale") {
			status, code = 409, "drive.cursor_stale"
			if strings.Contains(err.Error(), "share.") {
				code = "share.cursor_stale"
			}
		} else if err.Error() == "cache.minimum_not_met" {
			status, code = 409, "cache.minimum_not_met"
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(status, httpapi.ErrorEnvelope(c, code, strings.ReplaceAll(code, ".", " ")))
		return
	}
	if nonce != "" {
		bounded, cancel = cache.budget(ctx)
		_, _ = cache.FinishFill(bounded, domain.Epoch, snapshot.Evidence, nonce)
		cancel()
	}
	for guard, nonce := range guardNonces {
		if nonce != "" {
			bounded, cancel = cache.budget(ctx)
			_, _ = cache.FinishFill(bounded, domain.Epoch, guardProofs[guard], nonce)
			cancel()
		}
	}
	headers(c, domain.Epoch, snapshot.Evidence, query)
	c.JSON(200, snapshot.Body)
}
func headers(c *gin.Context, epoch uuid.UUID, e readprotocol.Evidence, query string) {
	c.Header("ETag", ETag(epoch, e, query))
	c.Header("X-Cache-Protocol", "1")
	c.Header("X-Cache-Epoch", epoch.String())
	c.Header("X-Cache-Valid-Until", e.ValidUntil.UTC().Format(time.RFC3339Nano))
	c.Header("X-Scope-Revision", e.Revision)
	c.Header("Cache-Control", "private, no-cache")
	c.Header("Vary", "Authorization, X-Client-Cache-Protocol")
	if e.BoundaryAt != nil {
		c.Header("X-Cache-Next-Boundary", e.BoundaryAt.UTC().Format(time.RFC3339Nano))
	}
}

func WriteHeaders(c *gin.Context, epoch uuid.UUID, e readprotocol.Evidence, query string) {
	headers(c, epoch, e, query)
}
