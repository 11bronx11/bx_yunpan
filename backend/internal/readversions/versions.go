// Package readversions maintains local read scopes at the end of a domain
// transaction, after its existing business locks. It does no network I/O.
package readversions

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/eventcontract"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Scope = readprotocol.Scope
type Evidence = readprotocol.Evidence
type Bundle = readprotocol.Bundle
type Domain struct {
	Name                  string
	ProtocolVersion       int
	Epoch                 uuid.UUID
	ConditionalEnabled    bool
	ConfigurationRevision int64
	ObservedAt            time.Time `gorm:"column:observed_at"`
}

func (Domain) TableName() string { return "cache_domains" }

type txKey struct{}
type batchKey struct{}
type observationKey struct{}

func Batched(tx *gorm.DB) bool { _, ok := tx.Statement.Context.Value(batchKey{}).(*batch); return ok }
func Snapshot(tx *gorm.DB, started time.Time) *gorm.DB {
	return tx.WithContext(context.WithValue(tx.Statement.Context, observationKey{}, started))
}

type batch struct {
	scopes     map[Scope]string
	sessions   map[uuid.UUID]Scope
	finalizers []func(*gorm.DB, Bundle) error
	bundle     Bundle
}

func Media(object uuid.UUID) Scope { return Scope{Type: "media", OwnerID: object, ResourceID: object} }
func EnsureMedia(tx *gorm.DB, object uuid.UUID) error {
	return tx.Exec("INSERT INTO media_read_versions(object_id) VALUES(?) ON CONFLICT DO NOTHING", object).Error
}

func Operation(tx *gorm.DB, id uuid.UUID) {
	if b, ok := tx.Statement.Context.Value(batchKey{}).(*batch); ok {
		b.bundle.OperationID = id
	}
}

func Directory(owner, id uuid.UUID) Scope {
	return Scope{Type: "directory", OwnerID: owner, ResourceID: id}
}
func File(owner, id uuid.UUID) Scope { return Scope{Type: "file", OwnerID: owner, ResourceID: id} }
func Tree(owner uuid.UUID) Scope     { return Scope{Type: "tree", OwnerID: owner, ResourceID: owner} }
func Shares(owner uuid.UUID) Scope   { return Scope{Type: "shares", OwnerID: owner, ResourceID: owner} }

// Database allows a mutation coordinator to reuse the exact domain transaction.
func Database(ctx context.Context, db *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return db.WithContext(ctx)
}
func Transaction(db *gorm.DB, fn func(*gorm.DB) error, opts ...*sql.TxOptions) error {
	if _, ok := db.Statement.Context.Value(batchKey{}).(*batch); ok {
		return fn(db)
	}
	b := &batch{scopes: map[Scope]string{}, sessions: map[uuid.UUID]Scope{}}
	return db.Transaction(func(tx *gorm.DB) error {
		ctx := context.WithValue(tx.Statement.Context, batchKey{}, b)
		ctx = context.WithValue(ctx, txKey{}, tx)
		tx = tx.WithContext(ctx)
		if err := fn(tx); err != nil {
			return err
		}
		if err := flush(tx, b); err != nil {
			return err
		}
		for _, finish := range b.finalizers {
			if err := finish(tx, b.bundle); err != nil {
				return err
			}
		}
		return nil
	}, opts...)
}
func Mark(tx *gorm.DB, state string, scopes ...Scope) error {
	b, ok := tx.Statement.Context.Value(batchKey{}).(*batch)
	if !ok {
		return errors.New("read version writes require readversions.Transaction")
	}
	for _, s := range scopes {
		if !s.Valid() || (state != "readable" && state != "deleted") {
			return errors.New("invalid read version impact")
		}
		if b.scopes[s] != "deleted" {
			b.scopes[s] = state
		}
	}
	return nil
}
func After(tx *gorm.DB, fn func(*gorm.DB, Bundle) error) error {
	b, ok := tx.Statement.Context.Value(batchKey{}).(*batch)
	if !ok {
		return errors.New("missing read version transaction")
	}
	b.finalizers = append(b.finalizers, fn)
	return nil
}
func Completed(tx *gorm.DB, session, owner, folder uuid.UUID) error {
	b, ok := tx.Statement.Context.Value(batchKey{}).(*batch)
	if !ok {
		return errors.New("missing read version transaction")
	}
	b.sessions[session] = Directory(owner, folder)
	return nil
}
func EnsureOwner(tx *gorm.DB, owner uuid.UUID) error {
	return tx.Exec("INSERT INTO owner_read_versions(owner_id) VALUES(?) ON CONFLICT DO NOTHING", owner).Error
}
func EnsureFolder(tx *gorm.DB, owner, folder uuid.UUID) error {
	return tx.Exec("INSERT INTO folder_read_versions(folder_id,owner_id,state) VALUES(?,?,'readable') ON CONFLICT DO NOTHING", folder, owner).Error
}
func CurrentDomain(tx *gorm.DB) (Domain, error) {
	var d Domain
	err := tx.Raw("SELECT *,statement_timestamp() AS observed_at FROM cache_domains WHERE name='core'").Scan(&d).Error
	if err == nil && d.Epoch == uuid.Nil {
		err = gorm.ErrRecordNotFound
	}
	return d, err
}

func flush(tx *gorm.DB, b *batch) error {
	if len(b.scopes) == 0 {
		return nil
	}
	domain, err := CurrentDomain(tx)
	if err != nil {
		return err
	}
	operationID := b.bundle.OperationID
	if operationID == uuid.Nil {
		operationID = uuid.New()
	}
	b.bundle = Bundle{OperationID: operationID, Source: "core", Epoch: domain.Epoch, SchemaVersion: 1}
	scopes := make([]Scope, 0, len(b.scopes))
	for s := range b.scopes {
		scopes = append(scopes, s)
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].Key() < scopes[j].Key() })
	for _, s := range scopes {
		var row struct {
			Revision   int64
			ObservedAt time.Time
			Identity   string
		}
		var q *gorm.DB
		switch s.Type {
		case "directory":
			q = tx.Raw(`UPDATE folder_read_versions SET children_revision=children_revision+1,state=?,updated_at=clock_timestamp()
                WHERE owner_id=? AND folder_id=? RETURNING children_revision AS revision,clock_timestamp() AS observed_at`, b.scopes[s], s.OwnerID, s.ResourceID).Scan(&row)
		case "tree", "shares":
			column := "tree_revision"
			if s.Type == "shares" {
				column = "shares_revision"
			}
			q = tx.Raw("UPDATE owner_read_versions SET "+column+"="+column+"+1,updated_at=clock_timestamp() WHERE owner_id=? RETURNING "+column+" AS revision,clock_timestamp() AS observed_at", s.OwnerID).Scan(&row)
		case "file":
			q = tx.Raw("SELECT e.version AS revision,clock_timestamp() AS observed_at,o.id::text||':'||o.content_generation::text AS identity FROM file_entries e JOIN file_objects o ON o.id=e.object_id WHERE e.id=? AND e.owner_id=?", s.ResourceID, s.OwnerID).Scan(&row)
		case "media":
			q = tx.Raw("UPDATE media_read_versions SET revision=revision+1,updated_at=clock_timestamp() WHERE object_id=? RETURNING revision,clock_timestamp() AS observed_at", s.ResourceID).Scan(&row)
		default:
			return errors.New("unsupported core write scope")
		}
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 || row.Revision < 1 {
			return errors.New("missing persistent read version")
		}
		e := Evidence{Scope: s, Revision: strconv.FormatInt(row.Revision, 10), State: b.scopes[s], ObservedAt: row.ObservedAt, ValidUntil: row.ObservedAt.Add(time.Minute)}
		e.Identity = row.Identity
		// Share time windows require a fresh snapshot; write evidence deliberately
		// expires immediately at the closest boundary (computed by Observe).
		if s.Type == "shares" || s.Type == "media" {
			e, err = Observe(tx, s, time.Minute)
			if err != nil {
				return err
			}
		}
		b.bundle.Scopes = append(b.bundle.Scopes, e)
	}
	for session, s := range b.sessions {
		for _, e := range b.bundle.Scopes {
			if e.Scope == s {
				if err := tx.Exec("UPDATE upload_sessions SET completed_directory_revision=?,completed_cache_epoch=? WHERE id=? AND status='completed'", e.Revision, domain.Epoch, session).Error; err != nil {
					return err
				}
			}
		}
	}
	for i := 0; i < len(b.bundle.Scopes); i += 100 {
		end := i + 100
		if end > len(b.bundle.Scopes) {
			end = len(b.bundle.Scopes)
		}
		part := b.bundle
		part.Scopes = b.bundle.Scopes[i:end]
		if err := outbox.AddTyped(tx.Statement.Context, tx, eventcontract.EnvelopeInput{EventType: readprotocol.Event, AggregateID: part.OperationID, AggregateVersion: 1, Producer: "read-versions", Payload: part}); err != nil {
			return err
		}
	}
	return nil
}

// Observe must run in the caller's repeatable-read snapshot. Start the proof
// clock in the FIRST SELECT, before any subsequent content queries.
func Observe(tx *gorm.DB, s Scope, ttl time.Duration) (Evidence, error) {
	e := Evidence{Scope: s, State: "readable"}
	var row struct {
		Revision         int64
		State            string
		ObservedAt       time.Time
		BoundaryAt       *time.Time
		TemporalRevision string
		Identity         string
	}
	var q *gorm.DB
	switch s.Type {
	case "directory":
		q = tx.Raw(`SELECT children_revision AS revision,state,clock_timestamp() AS observed_at FROM folder_read_versions WHERE folder_id=? AND owner_id=?`, s.ResourceID, s.OwnerID).Scan(&row)
	case "tree", "shares":
		col := "tree_revision"
		if s.Type == "shares" {
			col = "shares_revision"
		}
		q = tx.Raw("SELECT "+col+" AS revision,'readable' AS state,clock_timestamp() AS observed_at FROM owner_read_versions WHERE owner_id=?", s.OwnerID).Scan(&row)
	case "file":
		q = tx.Raw(`SELECT e.version AS revision,CASE WHEN e.deleted_at IS NULL AND o.status='ready' THEN 'readable' ELSE 'deleted' END AS state,clock_timestamp() AS observed_at,o.id::text||':'||o.content_generation::text AS identity FROM file_entries e JOIN file_objects o ON o.id=e.object_id WHERE e.id=? AND e.owner_id=?`, s.ResourceID, s.OwnerID).Scan(&row)
	case "media":
		q = tx.Raw(`SELECT r.revision,'readable' AS state,clock_timestamp() AS observed_at,
 o.id::text||':'||o.content_generation::text||':'||COALESCE(v.id::text,'pending')||':thumbnail-v1' AS identity
 FROM media_read_versions r JOIN file_objects o ON o.id=r.object_id
 LEFT JOIN object_variants v ON v.object_id=o.id AND v.variant_type='thumbnail' AND v.pipeline_version='thumbnail-v1' AND v.status='ready'
 WHERE r.object_id=?`, s.ResourceID).Scan(&row)
	default:
		return e, errors.New("unsupported observation scope")
	}
	if q.Error != nil {
		return e, q.Error
	}
	if q.RowsAffected != 1 {
		return e, gorm.ErrRecordNotFound
	}
	e.Revision = strconv.FormatInt(row.Revision, 10)
	e.State = row.State
	e.Identity = row.Identity
	e.ObservedAt = row.ObservedAt
	if started, ok := tx.Statement.Context.Value(observationKey{}).(time.Time); ok {
		e.ObservedAt = started
	}
	e.ValidUntil = e.ObservedAt.Add(ttl)
	if s.Type == "shares" {
		var bounds struct {
			BoundaryAt       *time.Time
			TemporalRevision string
		}
		if err := tx.Raw(`SELECT min(expires_at) FILTER (WHERE expires_at > ?) AS boundary_at,
            COALESCE(extract(epoch FROM max(expires_at) FILTER (WHERE expires_at <= ?))::text,'0') AS temporal_revision
            FROM shares WHERE owner_id=? AND revoked_at IS NULL AND source_deleted_at IS NULL AND expires_at IS NOT NULL`, e.ObservedAt, e.ObservedAt, s.OwnerID).Scan(&bounds).Error; err != nil {
			return e, err
		}
		e.BoundaryAt = bounds.BoundaryAt
		e.TemporalRevision = bounds.TemporalRevision
		if bounds.BoundaryAt != nil && bounds.BoundaryAt.Before(e.ValidUntil) {
			e.ValidUntil = *bounds.BoundaryAt
		}
	}
	return e, nil
}
