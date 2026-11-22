package sharing

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/11bronx11/bx_yunpan/backend/internal/mutation"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (h *HTTP) WithReadCache(reader *readcache.HTTP) *HTTP  { h.read = reader; return h }
func (h *HTTP) WithMutations(m *mutation.Coordinator) *HTTP { h.mutations = m; return h }
func (h *HTTP) write(handler gin.HandlerFunc, sensitive bool) gin.HandlerFunc {
	if h.mutations == nil {
		return handler
	}
	return h.mutations.Wrap(handler, sensitive)
}
func (h *HTTP) readList(c *gin.Context, owner uuid.UUID, limit int) {
	status := c.DefaultQuery("status", "active")
	if limit < 1 || limit > 100 || (status != "active" && status != "expired" && status != "revoked" && status != "source_deleted") {
		h.writeError(c, ErrInvalidInput)
		return
	}
	scope := readversions.Shares(owner)
	base := "shares/1/" + status + "/" + strconv.Itoa(limit)
	query := base + "/" + c.Query("cursor")
	var cursor *readcache.Cursor
	var after shareCursor
	if raw := c.Query("cursor"); raw != "" {
		parsed, err := h.read.Decode(raw)
		if err != nil || parsed.Scope != scope || parsed.Query != base || json.Unmarshal(parsed.Anchor, &after) != nil || after.ID == uuid.Nil || after.Created.IsZero() {
			c.JSON(422, gin.H{"error": gin.H{"code": "share.invalid_cursor", "message": "invalid share cursor"}})
			return
		}
		cursor = &parsed
		c.Set("read-cache-cursor", parsed)
	}
	h.read.Read(c, scope, query, func(ctx context.Context, tx *gorm.DB, d readversions.Domain) (readcache.Snapshot, error) {
		e, err := readversions.Observe(tx, scope, h.read.Cache.ProofTTL())
		if err != nil {
			return readcache.Snapshot{}, err
		}
		if cursor != nil && (cursor.Epoch != d.Epoch || cursor.Revision != e.Revision || cursor.Temporal != e.TemporalRevision) {
			return readcache.Snapshot{}, errors.New("share.cursor_stale")
		}
		now := e.ObservedAt
		q := tx.Table("shares s").Select(`s.*, (s.source_deleted_at IS NULL) AS file_available,
          CASE WHEN s.source_deleted_at IS NOT NULL THEN 'source_deleted' WHEN s.revoked_at IS NOT NULL THEN 'revoked'
          WHEN s.expires_at <= ? THEN 'expired' ELSE 'active' END AS status`, now).Where("s.owner_id=?", owner)
		switch status {
		case "active":
			q = q.Where("s.source_deleted_at IS NULL AND s.revoked_at IS NULL AND (s.expires_at IS NULL OR s.expires_at>?)", now)
		case "expired":
			q = q.Where("s.source_deleted_at IS NULL AND s.revoked_at IS NULL AND s.expires_at<=?", now)
		case "revoked":
			q = q.Where("s.source_deleted_at IS NULL AND s.revoked_at IS NOT NULL")
		case "source_deleted":
			q = q.Where("s.source_deleted_at IS NOT NULL")
		}
		if cursor != nil {
			q = q.Where("(s.created_at,s.id)<(?,?)", after.Created, after.ID)
		}
		var rows []ShareView
		if err := q.Order("s.created_at DESC,s.id DESC").Limit(limit + 1).Scan(&rows).Error; err != nil {
			return readcache.Snapshot{}, err
		}
		more := len(rows) > limit
		next := ""
		if more {
			rows = rows[:limit]
			last := rows[len(rows)-1]
			anchor, _ := json.Marshal(shareCursor{Created: last.CreatedAt, ID: last.ID})
			next = h.read.Encode(readcache.Cursor{Protocol: 1, Epoch: d.Epoch, Scope: scope, Revision: e.Revision, Temporal: e.TemporalRevision, Query: base, Anchor: anchor})
		}
		items := make([]gin.H, 0, len(rows))
		for _, v := range rows {
			r := shareViewResponse(v)
			r["version"] = strconv.FormatInt(v.Version, 10)
			items = append(items, r)
		}
		return readcache.Snapshot{Evidence: e, Body: gin.H{"items": items, "page": gin.H{"has_more": more, "next_cursor": next}, "snapshot": gin.H{"epoch": d.Epoch, "shares_revision": e.Revision, "temporal_revision": e.TemporalRevision, "next_boundary_at": e.BoundaryAt}}}, nil
	})
}
func (h *HTTP) readShare(c *gin.Context, owner, id uuid.UUID) {
	scope := readversions.Shares(owner)
	h.read.Read(c, scope, "share/1/"+id.String(), func(ctx context.Context, tx *gorm.DB, d readversions.Domain) (readcache.Snapshot, error) {
		e, err := readversions.Observe(tx, scope, h.read.Cache.ProofTTL())
		if err != nil {
			return readcache.Snapshot{}, err
		}
		var share Share
		if err := tx.Where("owner_id=? AND id=?", owner, id).Take(&share).Error; err != nil {
			return readcache.Snapshot{}, err
		}
		status := "active"
		switch {
		case share.SourceDeletedAt != nil:
			status = "source_deleted"
		case share.RevokedAt != nil:
			status = "revoked"
		case share.ExpiresAt != nil && !share.ExpiresAt.After(e.ObservedAt):
			status = "expired"
		}
		r := shareViewResponse(ShareView{Share: share, FileAvailable: share.SourceDeletedAt == nil, Status: status})
		r["version"] = strconv.FormatInt(share.Version, 10)
		return readcache.Snapshot{Evidence: e, Body: r}, nil
	})
}

// Successful imports are checked before current source authorization. The
// unified HTTP receipt is the authoritative full result for new clients; this
// also repairs ordering for existing internal callers using share_imports.
func (s *Service) priorImport(ctx context.Context, user, share, target uuid.UUID, key string) (uuid.UUID, bool, error) {
	var row Import
	q := readversions.Database(ctx, s.db).Where("user_id=? AND idempotency_key=?", user, key).Find(&row)
	if q.Error != nil {
		return uuid.Nil, false, q.Error
	}
	if q.RowsAffected == 0 {
		return uuid.Nil, false, nil
	}
	if row.ShareID != share || row.TargetFolderID != target {
		return uuid.Nil, false, ErrConflict
	}
	return row.ImportedEntryID, true, nil
}
