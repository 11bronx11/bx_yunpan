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
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Receipt struct {
	TaskID                       uuid.UUID `gorm:"primaryKey"`
	SemanticKey                  string
	ProtocolVersion              int
	InputDigest, Source, Outcome string
	CoveredScopes                datatypes.JSON
	CompletedAt                  time.Time
}

func (Receipt) TableName() string { return "cache_projection_receipts" }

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
	if err != nil || digest != t.InputDigest || t.ProtocolVersion != 3 || (t.Kind != readprotocol.TaskKind && t.Kind != "cache.ai.version.publish") || json.Unmarshal(t.Input, &b) != nil || b.Validate() != nil {
		return b, Source{}, asynccontrol.ErrInvalid
	}
	source, ok := w.Sources[b.Source]
	if !ok || source.Read == nil || source.Write == nil || source.Cache == nil {
		return b, source, asynccontrol.ErrInvalid
	}
	target := asynccontrol.EffectCore
	if b.Source == "ai" {
		target = asynccontrol.EffectAI
	}
	if t.EffectTarget != target {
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
	var r Receipt
	q := source.Read.WithContext(ctx).Where("task_id=?", t.ID).Find(&r)
	if q.Error != nil {
		return asynccontrol.Completion{}, false, q.Error
	}
	if q.RowsAffected == 0 {
		return asynccontrol.Completion{}, false, nil
	}
	if r.SemanticKey != t.SemanticKey || r.InputDigest != t.InputDigest || r.ProtocolVersion != 3 || r.Source != b.Source {
		return asynccontrol.Completion{}, false, asynccontrol.ErrConflict
	}
	return completion(t, r.Outcome), true, nil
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
	raw, _ := json.Marshal(covered)
	r := Receipt{TaskID: t.ID, SemanticKey: t.SemanticKey, ProtocolVersion: 3, InputDigest: t.InputDigest, Source: b.Source, Outcome: asynccontrol.Succeeded, CoveredScopes: raw, CompletedAt: time.Now().UTC()}
	if err := source.Write.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&r).Error; err != nil {
		return asynccontrol.Completion{}, nil, err
	}
	if w.AfterReceipt != nil {
		if e := w.AfterReceipt(); e != nil {
			return asynccontrol.Completion{}, nil, e
		}
	}
	c, _, err := w.Lookup(ctx, t)
	return c, nil, err
}
