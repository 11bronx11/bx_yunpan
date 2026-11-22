package drive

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

func (s *Service) FileWithContext(ctx context.Context, owner, id uuid.UUID) (FileView, error) {
	reader := NewService(readversions.Database(ctx, s.db))
	return reader.loadFile(owner, id)
}
func (h *HTTP) WithReadCache(reader *readcache.HTTP) *HTTP  { h.read = reader; return h }
func (h *HTTP) WithMutations(m *mutation.Coordinator) *HTTP { h.mutations = m; return h }
func (h *HTTP) write(handler gin.HandlerFunc) gin.HandlerFunc {
	if h.mutations == nil {
		return handler
	}
	return h.mutations.Wrap(handler, false)
}
func (h *FileHTTP) WithReadCache(reader *readcache.HTTP) *FileHTTP  { h.read = reader; return h }
func (h *FileHTTP) WithMutations(m *mutation.Coordinator) *FileHTTP { h.mutations = m; return h }
func (h *FileHTTP) write(handler gin.HandlerFunc) gin.HandlerFunc {
	if h.mutations == nil {
		return handler
	}
	return h.mutations.Wrap(handler, false)
}
func stableFolder(folder Folder) gin.H {
	r := folderResponse(folder)
	r["version"] = strconv.FormatInt(folder.Version, 10)
	r["node_version"] = r["version"]
	return r
}
func stableFile(file FileView) gin.H {
	file.AIStatus = nil
	r := FileResponse(file)
	r["version"] = strconv.FormatInt(file.Version, 10)
	r["node_version"] = r["version"]
	r["content_generation"] = strconv.FormatInt(file.ContentGeneration, 10)
	return r
}

func (h *HTTP) readChildren(c *gin.Context, owner, folder uuid.UUID, limit int) {
	sortName := c.DefaultQuery("sort", "name_asc")
	if sortName != "name_asc" && sortName != "name_desc" {
		h.writeError(c, ErrInvalidInput)
		return
	}
	scope := readversions.Directory(owner, folder)
	baseQuery := "children/1/" + sortName + "/" + strconv.Itoa(limit)
	query := baseQuery + "/" + c.Query("cursor")
	var cursor *readcache.Cursor
	var anchor *childCursor
	if raw := c.Query("cursor"); raw != "" {
		parsed, err := h.read.Decode(raw)
		var a childCursor
		if err != nil || parsed.Scope != scope || parsed.Query != baseQuery || json.Unmarshal(parsed.Anchor, &a) != nil || a.ID == uuid.Nil || a.Name == "" || (a.Kind != childFile && a.Kind != childFolder) {
			h.writeError(c, ErrInvalidCursor)
			return
		}
		cursor = &parsed
		c.Set("read-cache-cursor", parsed)
		anchor = &a
	}
	h.read.Read(c, scope, query, func(ctx context.Context, tx *gorm.DB, d readversions.Domain) (readcache.Snapshot, error) {
		evidence, err := readversions.Observe(tx, scope, h.read.Cache.ProofTTL())
		if err != nil {
			return readcache.Snapshot{}, err
		}
		if evidence.State != "readable" {
			return readcache.Snapshot{}, gorm.ErrRecordNotFound
		}
		if cursor != nil && (cursor.Epoch != d.Epoch || cursor.Revision != evidence.Revision) {
			return readcache.Snapshot{}, errors.New("drive.cursor_stale")
		}
		reader := NewService(tx)
		items, err := reader.loadChildrenPage(ctx, owner, folder, anchor, limit, sortName)
		if err != nil {
			return readcache.Snapshot{}, err
		}
		more := len(items) > limit
		if more {
			items = items[:limit]
		}
		next := ""
		if more && len(items) > 0 {
			last := items[len(items)-1]
			a, _ := json.Marshal(childCursor{Kind: last.kind, Name: last.name, ID: last.id})
			next = h.read.Encode(readcache.Cursor{Protocol: 1, Epoch: d.Epoch, Scope: scope, Revision: evidence.Revision, Query: baseQuery, Anchor: a})
		}
		rows := make([]gin.H, 0, len(items))
		for _, item := range items {
			if item.folder != nil {
				rows = append(rows, stableFolder(*item.folder))
			} else {
				rows = append(rows, stableFile(*item.file))
			}
		}
		return readcache.Snapshot{Evidence: evidence, Body: gin.H{"items": rows, "page": gin.H{"has_more": more, "next_cursor": next}, "snapshot": gin.H{"epoch": d.Epoch, "folder_id": folder, "children_revision": evidence.Revision}}}, nil
	})
}
func (h *HTTP) readRoot(c *gin.Context, owner uuid.UUID) {
	h.read.Read(c, readversions.Tree(owner), "root/1", func(ctx context.Context, tx *gorm.DB, d readversions.Domain) (readcache.Snapshot, error) {
		e, err := readversions.Observe(tx, readversions.Tree(owner), h.read.Cache.ProofTTL())
		if err != nil {
			return readcache.Snapshot{}, err
		}
		root, err := NewService(tx).Root(owner)
		return readcache.Snapshot{Evidence: e, Body: stableFolder(root)}, err
	})
}
func (h *HTTP) readBreadcrumb(c *gin.Context, owner, folder uuid.UUID) {
	h.read.Read(c, readversions.Tree(owner), "breadcrumb/1/"+folder.String(), func(ctx context.Context, tx *gorm.DB, d readversions.Domain) (readcache.Snapshot, error) {
		e, err := readversions.Observe(tx, readversions.Tree(owner), h.read.Cache.ProofTTL())
		if err != nil {
			return readcache.Snapshot{}, err
		}
		folders, err := NewService(tx).Breadcrumb(owner, folder)
		if err != nil {
			return readcache.Snapshot{}, gorm.ErrRecordNotFound
		}
		items := make([]gin.H, 0, len(folders))
		for _, f := range folders {
			items = append(items, stableFolder(f))
		}
		return readcache.Snapshot{Evidence: e, Body: gin.H{"items": items}}, nil
	}, readversions.Directory(owner, folder))
}
func (h *FileHTTP) readFile(c *gin.Context, owner, id uuid.UUID) {
	scope := readversions.File(owner, id)
	h.read.Read(c, scope, "file/1", func(ctx context.Context, tx *gorm.DB, d readversions.Domain) (readcache.Snapshot, error) {
		e, err := readversions.Observe(tx, scope, h.read.Cache.ProofTTL())
		if err != nil {
			return readcache.Snapshot{}, err
		}
		if e.State != "readable" {
			return readcache.Snapshot{}, gorm.ErrRecordNotFound
		}
		file, err := NewService(tx).loadFile(owner, id)
		return readcache.Snapshot{Evidence: e, Body: stableFile(file)}, err
	})
}
