// Package cachejobs adapts external Redis effects to v3 without executing
// network calls in a domain transaction or creating another task authority.
package cachejobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readcache"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Source struct {
	Read, Write *gorm.DB
	Cache       *readcache.Cache
	Observe     func(*gorm.DB, readprotocol.Scope, time.Duration) (readprotocol.Evidence, error)
}
type Worker struct {
	Sources                map[string]Source
	AfterLua, AfterReceipt func() error
}

func (w *Worker) input(t asynccontrol.Task) (readprotocol.Bundle, Source, error) {
	var b readprotocol.Bundle
	digest, _, err := asynccontrol.Digest(t.Input)
	if err != nil || digest != t.InputDigest || !t.IsDirect() || (t.Kind != readprotocol.TaskKind && t.Kind != "cache.ai.version.publish") || json.Unmarshal(t.Input, &b) != nil || b.Validate() != nil {
		return b, Source{}, asynccontrol.ErrInvalid
	}
	source, ok := w.Sources[b.Source]
	if !ok || source.Read == nil || source.Write == nil || source.Cache == nil {
		return b, source, asynccontrol.ErrInvalid
	}
	target := asynccontrol.EffectCore
	kind := readprotocol.TaskKind
	if b.Source == "ai" {
		target, kind = asynccontrol.EffectAI, "cache.ai.version.publish"
	}
	if t.EffectTarget != target || t.Kind != kind {
		return b, source, asynccontrol.ErrConflict
	}
	return b, source, nil
}
func completion(t asynccontrol.Task, outcome string) asynccontrol.Completion {
	return asynccontrol.Completion{TaskID: t.ID, InputDigest: t.InputDigest, ContractVersion: t.ContractVersion, Outcome: outcome, Refs: json.RawMessage(`{}`)}
}
func (w *Worker) Lookup(ctx context.Context, t asynccontrol.Task) (asynccontrol.Completion, bool, error) {
	b, source, err := w.input(t)
	if err != nil {
		return asynccontrol.Completion{}, false, err
	}
	type receipt struct {
		TaskID, ResultID                 uuid.UUID
		InputDigest, EffectKind, Outcome string
		SemanticKey                      string
	}
	read := source.Read.WithContext(ctx)
	if b.Source == "core" {
		read = read.Table("core_cache_receipts").Where("semantic_key=? OR task_id=?", t.SemanticKey, t.ID)
	} else {
		read = read.Table("ai_commit_receipts").Select("task_id,result_id,input_digest,effect_kind,outcome,published_refs->>'semantic_key' AS semantic_key").
			Where("task_id=? AND effect_kind=?", t.ID, t.Kind)
	}
	var rows []receipt
	q := read.Limit(2).Find(&rows)
	if q.Error != nil || len(rows) == 0 {
		return asynccontrol.Completion{}, false, q.Error
	}
	row := rows[0]
	if len(rows) != 1 || row.TaskID != t.ID || row.ResultID != t.ReceiptID() ||
		row.SemanticKey != t.SemanticKey || row.InputDigest != t.InputDigest || row.EffectKind != t.Kind {
		return asynccontrol.Completion{}, false, asynccontrol.ErrConflict
	}
	c := completion(t, row.Outcome)
	err = c.Validate(t)
	return c, err == nil, err
}

func (w *Worker) Execute(ctx context.Context, t asynccontrol.Task) (asynccontrol.Completion, *time.Time, error) {
	b, source, err := w.input(t)
	if err != nil {
		return asynccontrol.Completion{}, nil, err
	}
	if t.Phase == "reconcile" {
		return asynccontrol.Completion{}, nil, asynccontrol.ErrReceiptMissing
	}
	if c, found, e := w.Lookup(ctx, t); e != nil || found {
		return c, nil, e
	}
	domain, valid := source.Cache.Current()
	if !valid {
		return asynccontrol.Completion{}, nil, readcache.ErrUnavailable
	}
	covered := make([]readprotocol.Evidence, 0, len(b.Scopes))
	for _, e := range b.Scopes {
		one := b
		one.Scopes = []readprotocol.Evidence{e}
		if b.Epoch == domain.Epoch && e.ValidUntil.After(time.Now().Add(source.Cache.Options.ClockMargin)) {
			if err := source.Cache.AdvanceCommitted(ctx, one); err != nil {
				return asynccontrol.Completion{}, nil, err
			}
			covered = append(covered, e)
			continue
		}
		// An old epoch/event is a request to observe current authority. It is
		// never relabelled with the current epoch and its old numeric revision.
		nonce, err := source.Cache.BeginFill(ctx, domain.Epoch, e.Scope)
		if err != nil {
			return asynccontrol.Completion{}, nil, err
		}
		if nonce == "" {
			if r, ok := source.Cache.Get(ctx, domain.Epoch, e.Scope); ok {
				covered = append(covered, r.Evidence)
				continue
			}
			return asynccontrol.Completion{}, nil, readcache.ErrUnavailable
		}
		observe := source.Observe
		if observe == nil {
			observe = readversions.Observe
		}
		var current readprotocol.Evidence
		observationScope := e.Scope
		err = source.Read.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var observeErr error
			current, observeErr = observe(tx, observationScope, source.Cache.ProofTTL())
			return observeErr
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return asynccontrol.Completion{}, nil, err
		}
		result, err := source.Cache.FinishFill(ctx, domain.Epoch, current, nonce)
		if err != nil {
			return asynccontrol.Completion{}, nil, err
		}
		if result != "advanced" && result != "newer_present" {
			return asynccontrol.Completion{}, nil, errors.New("cache rebuild " + result)
		}
		covered = append(covered, current)
	}
	if w.AfterLua != nil {
		if e := w.AfterLua(); e != nil {
			return asynccontrol.Completion{}, nil, e
		}
	}
	raw, err := json.Marshal(map[string]any{"covered_scopes": covered, "semantic_key": t.SemanticKey})
	if err != nil {
		return asynccontrol.Completion{}, nil, err
	}
	resultDigest, _, err := asynccontrol.Digest(raw)
	if err != nil {
		return asynccontrol.Completion{}, nil, err
	}
	values := map[string]any{
		"task_id": t.ID, "result_id": t.ReceiptID(), "input_digest": t.InputDigest,
		"result_digest": resultDigest, "effect_kind": t.Kind, "outcome": asynccontrol.Succeeded,
	}
	write := source.Write.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true})
	if b.Source == "core" {
		values["semantic_key"], values["result_refs"] = t.SemanticKey, string(raw)
		write = write.Table("core_cache_receipts")
	} else {
		values["generation"], values["contract_version"] = t.Generation, t.ContractVersion
		values["artifact_hash"], values["published_refs"] = "", string(raw)
		write = write.Table("ai_commit_receipts")
	}
	if err := write.Create(values).Error; err != nil {
		return asynccontrol.Completion{}, nil, err
	}
	if w.AfterReceipt != nil {
		if e := w.AfterReceipt(); e != nil {
			return asynccontrol.Completion{}, nil, e
		}
	}
	c, found, err := w.Lookup(ctx, t)
	if err == nil && !found {
		err = asynccontrol.ErrReceiptMissing
	}
	return c, nil, err
}
