package readversions

import (
	"errors"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"testing"
)

func TestScopeBatchRollbackNoPropagationAndTombstone(t *testing.T) {
	db := testdb.Business(t)
	owner, a, b := uuid.New(), uuid.New(), uuid.New()
	if err := EnsureOwner(db, owner); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{a, b} {
		if err := EnsureFolder(db, owner, id); err != nil {
			t.Fatal(err)
		}
	}
	boom := errors.New("injected rollback")
	if err := Transaction(db, func(tx *gorm.DB) error { _ = Mark(tx, "readable", Directory(owner, a)); return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	read := func(id uuid.UUID) string {
		e, err := Observe(db, Directory(owner, id), 60000000000)
		if err != nil {
			t.Fatal(err)
		}
		return e.Revision
	}
	if read(a) != "1" {
		t.Fatal("D04 rolled-back bump escaped")
	}
	if err := Transaction(db, func(tx *gorm.DB) error {
		if err := Mark(tx, "readable", Directory(owner, a), Directory(owner, a)); err != nil {
			return err
		}
		return Mark(tx, "readable", Directory(owner, a))
	}); err != nil {
		t.Fatal(err)
	}
	if read(a) != "2" || read(b) != "1" {
		t.Fatal("D01/D02 duplicate bump or unrelated directory changed")
	}
	var events int64
	db.Table("outbox_events").Count(&events)
	if events != 1 {
		t.Fatal("projection not atomic", events)
	}
	if err := Transaction(db, func(tx *gorm.DB) error { return Mark(tx, "deleted", Directory(owner, a)) }); err != nil {
		t.Fatal(err)
	}
	e, err := Observe(db, Directory(owner, a), 60000000000)
	if err != nil || e.State != "deleted" || e.Revision != "3" {
		t.Fatal("D07", e, err)
	}
}
