package drive

import (
	"context"
	"database/sql"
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

type mediaRequest struct {
	EntryID        uuid.UUID `json:"entry_id"`
	Variant        string    `json:"variant"`
	CachedIdentity string    `json:"cached_identity"`
	HasBytes       bool      `json:"has_bytes"`
	HasValidURL    bool      `json:"has_valid_url"`
	AcquireURL     bool      `json:"acquire_url_if_needed"`
}

// mediaDescriptors collects only visible client demand. Version hits authorize
// descriptor reuse; every newly issued URL rechecks current business facts.
func (h *FileHTTP) mediaDescriptors(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var request struct {
		Items []mediaRequest `json:"items"`
	}
	if c.ShouldBindJSON(&request) != nil || len(request.Items) == 0 || len(request.Items) > 100 || h.read == nil {
		c.JSON(422, httpapi.ErrorEnvelope(c, "media.invalid_request", "invalid media batch"))
		return
	}
	owner, _ := httpapi.PrincipalID(c)
	cache := h.read.Cache
	domain, lease := cache.Current()
	ctx, cancelRequest := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancelRequest()
	files := map[uuid.UUID]readprotocol.Evidence{}
	media := map[uuid.UUID]readprotocol.Evidence{}
	fileNonces := map[uuid.UUID]string{}
	mediaNonces := map[uuid.UUID]string{}
	missing := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	bounded, cancel := context.WithTimeout(ctx, cache.Options.RedisBudget)
	for _, item := range request.Items {
		if item.EntryID == uuid.Nil || item.Variant != "thumbnail-v1" {
			cancel()
			c.JSON(422, httpapi.ErrorEnvelope(c, "media.invalid_request", "invalid media item"))
			return
		}
		if seen[item.EntryID] {
			continue
		}
		seen[item.EntryID] = true
		s := readversions.File(owner, item.EntryID)
		if r, hit := cache.Get(bounded, domain.Epoch, s); lease && hit && r.Identity != "" {
			files[item.EntryID] = r.Evidence
		} else {
			missing = append(missing, item.EntryID)
			fileNonces[item.EntryID], _ = cache.BeginFill(bounded, domain.Epoch, s)
		}
	}
	cancel()
	if len(missing) > 0 {
		release, err := cache.Acquire(ctx)
		if err != nil {
			c.Header("Retry-After", "1")
			c.Status(503)
			return
		}
		var rows []struct {
			ID, ObjectID    uuid.UUID
			Revision        string
			State, Identity string
			ObservedAt      time.Time
		}
		err = cache.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tx.Raw(`SELECT e.id,e.version::text AS revision,
          CASE WHEN e.deleted_at IS NULL AND o.status='ready' THEN 'readable' ELSE 'deleted' END AS state,
          o.id::text||':'||o.content_generation::text AS identity,statement_timestamp() AS observed_at
          FROM file_entries e JOIN file_objects o ON o.id=e.object_id WHERE e.owner_id=? AND e.id IN ?`, owner, missing).Scan(&rows).Error
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		release()
		if err != nil {
			c.Status(503)
			return
		}
		bounded, cancel = context.WithTimeout(ctx, cache.Options.RedisBudget)
		for _, r := range rows {
			e := readprotocol.Evidence{Scope: readversions.File(owner, r.ID), Revision: r.Revision, State: r.State, Identity: r.Identity, ObservedAt: r.ObservedAt, ValidUntil: r.ObservedAt.Add(cache.ProofTTL())}
			files[r.ID] = e
			if nonce := fileNonces[r.ID]; nonce != "" {
				_, _ = cache.FinishFill(bounded, domain.Epoch, e, nonce)
			}
		}
		cancel()
	}
	objectIDs := []uuid.UUID{}
	seenObjects := map[uuid.UUID]bool{}
	bounded, cancel = context.WithTimeout(ctx, cache.Options.RedisBudget)
	for _, f := range files {
		if f.State != "readable" {
			continue
		}
		parts := strings.Split(f.Identity, ":")
		if len(parts) != 2 {
			continue
		}
		id, err := uuid.Parse(parts[0])
		if err != nil || seenObjects[id] {
			continue
		}
		seenObjects[id] = true
		if r, hit := cache.Get(bounded, domain.Epoch, readversions.Media(id)); lease && hit {
			media[id] = r.Evidence
		} else {
			objectIDs = append(objectIDs, id)
			mediaNonces[id], _ = cache.BeginFill(bounded, domain.Epoch, readversions.Media(id))
		}
	}
	cancel()
	if len(objectIDs) > 0 {
		release, err := cache.Acquire(ctx)
		if err != nil {
			c.Header("Retry-After", "1")
			c.Status(503)
			return
		}
		var rows []struct {
			ID                 uuid.UUID
			Revision, Identity string
			ObservedAt         time.Time
		}
		err = cache.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tx.Raw(`SELECT o.id,r.revision::text AS revision,statement_timestamp() AS observed_at,
          o.id::text||':'||o.content_generation::text||':'||COALESCE(v.id::text,'pending')||':thumbnail-v1' AS identity
          FROM file_objects o JOIN media_read_versions r ON r.object_id=o.id
          LEFT JOIN object_variants v ON v.object_id=o.id AND v.variant_type='thumbnail' AND v.pipeline_version='thumbnail-v1' AND v.status='ready'
          WHERE o.id IN ?`, objectIDs).Scan(&rows).Error
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		release()
		if err != nil {
			c.Status(503)
			return
		}
		bounded, cancel = context.WithTimeout(ctx, cache.Options.RedisBudget)
		for _, r := range rows {
			e := readprotocol.Evidence{Scope: readversions.Media(r.ID), Revision: r.Revision, State: "readable", Identity: r.Identity, ObservedAt: r.ObservedAt, ValidUntil: r.ObservedAt.Add(cache.ProofTTL())}
			media[r.ID] = e
			if nonce := mediaNonces[r.ID]; nonce != "" {
				_, _ = cache.FinishFill(bounded, domain.Epoch, e, nonce)
			}
		}
		cancel()
	}
	items := make([]gin.H, 0, len(request.Items))
	for _, item := range request.Items {
		r := gin.H{"entry_id": item.EntryID, "state": "not_found"}
		f, ok := files[item.EntryID]
		if ok && f.State == "readable" {
			fp := strings.Split(f.Identity, ":")
			if len(fp) != 2 {
				r["state"] = "unavailable"
				items = append(items, r)
				continue
			}
			object, _ := uuid.Parse(fp[0])
			m, found := media[object]
			mp := strings.Split(m.Identity, ":")
			if !found || len(mp) != 4 || mp[0] != fp[0] || mp[1] != fp[1] {
				r["state"] = "unavailable"
			} else {
				r["identity"] = m.Identity
				r["object_id"] = object
				r["content_generation"] = mp[1]
				r["variant_revision"] = m.Revision
				r["valid_until"] = m.ValidUntil
				r["variant"] = "thumbnail-v1"
				if mp[2] == "pending" {
					r["state"] = "not_ready"
				} else {
					same := item.CachedIdentity == m.Identity
					r["state"] = "changed"
					if same {
						r["state"] = "unchanged"
					}
					if item.AcquireURL && (!same || (!item.HasBytes && !item.HasValidURL)) {
						url, expires, err := h.manager.thumbnailURL(ctx, owner, item.EntryID, m.Identity)
						if err != nil {
							r["state"] = "unavailable"
						} else {
							r["url"] = url
							r["expires_at"] = expires
						}
					}
				}
			}
		}
		items = append(items, r)
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "epoch": domain.Epoch})
}
func (m *FileManager) thumbnailURL(ctx context.Context, owner, file uuid.UUID, expected string) (string, time.Time, error) {
	var row struct{ Bucket, ObjectKey, Identity string }
	q := m.drive.db.WithContext(ctx).Raw(`SELECT o.bucket,v.object_key,o.id::text||':'||o.content_generation::text||':'||v.id::text||':thumbnail-v1' AS identity
      FROM file_entries e JOIN file_objects o ON o.id=e.object_id AND o.status='ready'
      JOIN object_variants v ON v.object_id=o.id AND v.variant_type='thumbnail' AND v.pipeline_version='thumbnail-v1' AND v.status='ready'
      WHERE e.id=? AND e.owner_id=? AND e.deleted_at IS NULL`, file, owner).Scan(&row)
	if q.Error != nil {
		return "", time.Time{}, q.Error
	}
	if q.RowsAffected != 1 || row.Identity != expected {
		return "", time.Time{}, ErrNotFound
	}
	m.signingCalls.Add(1)
	url, err := m.presigner.PresignedGetObject(ctx, row.Bucket, row.ObjectKey, m.readURLTTL, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	return url.String(), time.Now().UTC().Add(m.readURLTTL), nil
}
