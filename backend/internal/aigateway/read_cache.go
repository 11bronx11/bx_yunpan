package aigateway

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/drive"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/httpapi"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (h *HTTP) cacheOverview(c *gin.Context) {
	if !h.available(c) {
		return
	}
	owner, _ := httpapi.PrincipalID(c)
	id, err := uuid.Parse(c.Param("fileId"))
	if err != nil {
		c.Status(404)
		return
	}
	ctx := c.Request.Context()
	coreDomain, coreLease := h.ReadCache.Current()
	aiDomain, aiLease := h.AICache.Current()
	bounded, cancel := context.WithTimeout(ctx, h.ReadCache.Options.RedisBudget)
	f, fileHit := h.ReadCache.Get(bounded, coreDomain.Epoch, readversions.File(owner, id))
	cancel()
	var fileProof = f.Evidence
	fileNonce := ""
	if !coreLease || !fileHit || fileProof.Identity == "" {
		bounded, cancel = context.WithTimeout(ctx, h.ReadCache.Options.RedisBudget)
		if coreLease {
			fileNonce, _ = h.ReadCache.BeginFill(bounded, coreDomain.Epoch, readversions.File(owner, id))
		}
		cancel()
		release, e := h.ReadCache.Acquire(ctx)
		if e != nil {
			c.Header("Retry-After", "1")
			c.Status(503)
			return
		}
		err = h.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var e error
			fileProof, e = readversions.Observe(tx, readversions.File(owner, id), h.ReadCache.ProofTTL())
			return e
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		release()
		if err != nil || fileProof.State != "readable" {
			c.Status(404)
			return
		}
		if fileNonce != "" {
			bounded, cancel = context.WithTimeout(ctx, h.ReadCache.Options.RedisBudget)
			_, _ = h.ReadCache.FinishFill(bounded, coreDomain.Epoch, fileProof, fileNonce)
			cancel()
		}
	}
	if fileProof.State != "readable" {
		c.Status(404)
		return
	}
	var object uuid.UUID
	var generation int64
	// The identity is PG-authored object UUID + exact bigint generation.
	parts := strings.Split(fileProof.Identity, ":")
	if len(parts) != 2 {
		c.Status(503)
		return
	}
	object, err = uuid.Parse(parts[0])
	if err != nil {
		c.Status(503)
		return
	}
	generation, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		c.Status(503)
		return
	}
	objectScope := readprotocol.Scope{Type: "ai", OwnerID: object, ResourceID: object}
	publicScope := readprotocol.Scope{Type: "ai", OwnerID: owner, ResourceID: id}
	query := "ai-overview/1/" + aiprotocol.HashJSON(h.Profile) + "/" + fileProof.Identity
	bounded, cancel = context.WithTimeout(ctx, h.AICache.Options.RedisBudget)
	a, hit := h.AICache.Get(bounded, aiDomain.Epoch, objectScope)
	minimum := c.GetHeader("X-Min-Scope-Revision")
	if minimum != "" && !readprotocol.Revision(minimum) {
		cancel()
		c.Status(422)
		return
	}
	if c.GetHeader("X-Cache-Epoch") != aiDomain.Epoch.String() {
		minimum = ""
	}
	composite := a.Evidence
	composite.Scope = publicScope
	composite.Identity = query
	if c.GetHeader("X-Client-Cache-Protocol") == "1" && coreLease && aiLease && h.ReadCache.Options.Enabled && h.AICache.Options.Enabled && coreDomain.ConditionalEnabled && aiDomain.ConditionalEnabled && hit && a.State == "readable" && (minimum == "" || readprotocol.Compare(a.Revision, minimum) >= 0) && readcache.Match(c.GetHeader("If-None-Match"), readcache.ETag(aiDomain.Epoch, composite, query)) {
		// Both independently expiring access/publication proofs are required.
		if fileProof.ValidUntil.Before(composite.ValidUntil) {
			composite.ValidUntil = fileProof.ValidUntil
		}
		cancel()
		latestCore, validCore := h.ReadCache.Current()
		latestAI, validAI := h.AICache.Current()
		if !validCore || !validAI || !latestCore.ConditionalEnabled || !latestAI.ConditionalEnabled || latestCore.Epoch != coreDomain.Epoch || latestAI.Epoch != aiDomain.Epoch {
			c.Status(503)
			return
		}
		readcache.WriteHeaders(c, aiDomain.Epoch, composite, query)
		c.Status(http.StatusNotModified)
		return
	}
	nonce := ""
	if aiLease {
		nonce, _ = h.AICache.BeginObservation(bounded, aiDomain.Epoch, objectScope)
	}
	cancel()
	grant, err := h.grant(ctx, owner, aiprotocol.Scope{Mode: "selected", FileIDs: []uuid.UUID{id}})
	if err != nil {
		h.fail(c, err)
		return
	}
	bounded, cancel = context.WithTimeout(ctx, max(h.QueryTimeout, time.Second))
	defer cancel()
	response, err := h.Client.GetOverview(bounded, &pbv2.GetOverviewRequest{Grant: grant, FileId: id.String()})
	if err != nil {
		h.fail(c, err)
		return
	}
	out := asMap(response)
	delete(out, "cache_evidence")
	// Image publication is governed by media descriptors. It is not covered by
	// the AI PG overview revision, so omit those independently mutable fields.
	if response.PreviewKind == "image_thumbnail" {
		delete(out, "preview_kind")
		delete(out, "preview_state")
	} else {
		out["preview"] = gin.H{"kind": response.PreviewKind, "state": response.PreviewState}
	}
	out["status"] = indexStatus(response.Capabilities)
	out["ai_status"] = out["status"]
	proof := response.CacheEvidence
	if proof == nil {
		c.Header("Cache-Control", "no-store")
		c.JSON(200, out)
		return
	}
	epoch, e := uuid.Parse(proof.Epoch)
	observed, e2 := time.Parse(time.RFC3339Nano, proof.ObservedAt)
	until, e3 := time.Parse(time.RFC3339Nano, proof.ValidUntil)
	if e != nil || e2 != nil || e3 != nil || proof.ObjectId != object.String() || proof.ContentGeneration != strconv.FormatInt(generation, 10) || !readprotocol.Revision(proof.Revision) {
		c.Status(503)
		return
	}
	if minimum != "" && epoch == aiDomain.Epoch && readprotocol.Compare(proof.Revision, minimum) < 0 {
		c.JSON(409, httpapi.ErrorEnvelope(c, "cache.minimum_not_met", "AI revision below known minimum"))
		return
	}
	evidence := readprotocol.Evidence{Scope: objectScope, Revision: proof.Revision, State: "readable", Identity: object.String(), ObservedAt: observed, ValidUntil: until}
	if nonce != "" && epoch == aiDomain.Epoch {
		bounded, cancel := context.WithTimeout(ctx, h.AICache.Options.RedisBudget)
		_, _ = h.AICache.FinishFill(bounded, epoch, evidence, nonce)
		cancel()
	}
	evidence.Scope = publicScope
	evidence.Identity = query
	if fileProof.ValidUntil.Before(evidence.ValidUntil) {
		evidence.ValidUntil = fileProof.ValidUntil
	}
	readcache.WriteHeaders(c, epoch, evidence, query)
	c.JSON(200, out)
}
func (h *HTTP) batchStatuses(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var req struct {
		FileIDs []uuid.UUID `json:"file_ids"`
	}
	if c.ShouldBindJSON(&req) != nil || len(req.FileIDs) == 0 || len(req.FileIDs) > 100 {
		c.Status(422)
		return
	}
	owner, _ := httpapi.PrincipalID(c)
	files := make([]drive.FileView, len(req.FileIDs))
	for i, id := range req.FileIDs {
		if id == uuid.Nil {
			c.Status(422)
			return
		}
		files[i].ID = id
	}
	h.FileStatuses(c.Request.Context(), owner, files)
	items := make([]gin.H, 0, len(files))
	for _, f := range files {
		if f.AIStatus != nil {
			items = append(items, gin.H{"file_id": f.ID, "status": *f.AIStatus})
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"items": items, "poll_after_ms": 5000})
}
