package drive

import (
	"context"
	"errors"
	"testing"

	"github.com/11bronx11/bx_yunpan/backend/internal/ownerepoch"
	"github.com/google/uuid"
)

func TestDirectoryReadsObserveBackgroundPublicationWithoutInvalidatingOtherDirectories(t *testing.T) {
	f := seedPageFixture(t)
	ctx := context.Background()
	reader := NewService(f.db)
	if _, files, err := reader.Children(f.ownerID, f.source.ID); err != nil || len(files) != 1 {
		t.Fatalf("prime children: files=%v err=%v", files, err)
	}
	if _, files, _, _, err := reader.ChildrenPage(ctx, f.ownerID, f.source.ID, "", 50, ""); err != nil || len(files) != 1 {
		t.Fatalf("prime page: files=%v err=%v", files, err)
	}
	_, _, more, cursor, err := reader.ChildrenPage(ctx, f.ownerID, f.target.ID, "", 3, "")
	if err != nil || !more || cursor == "" {
		t.Fatalf("prime cursor: more=%v cursor=%q err=%v", more, cursor, err)
	}
	// The committer writes the independent background counter. An API cache
	// primed before that commit must observe the new entry immediately.
	background := f.db.WithContext(ownerepoch.Background(ctx))
	created, err := f.service.CreateFile(background, f.ownerID, f.source.ID, createMoveObject(t, background), "background.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ownerepoch.BumpContent(background, f.ownerID); err != nil {
		t.Fatal(err)
	}
	if _, files, err := reader.Children(f.ownerID, f.source.ID); err != nil || len(files) != 2 {
		t.Fatalf("background entry %s missing from cached children: files=%v err=%v", created.ID, files, err)
	}
	if _, files, _, _, err := reader.ChildrenPage(ctx, f.ownerID, f.source.ID, "", 50, ""); err != nil || len(files) != 2 {
		t.Fatalf("background entry missing from cached page: files=%v err=%v", files, err)
	}
	if _, _, _, _, err := reader.ChildrenPage(ctx, f.ownerID, f.target.ID, cursor, 3, ""); err != nil {
		t.Fatalf("unrelated background commit invalidated directory cursor: %v", err)
	}
}

func TestReadsAreIndependentOfLegacyAIStatus(t *testing.T) {
	f := moveFixtureAt(t, "TEST_LEGACY_POSTGRES_DSN")
	ctx := context.Background()
	reader := NewService(f.db)
	for _, want := range []string{"", "processing", "indexed", "processing", "failed", ""} {
		if want == "" {
			if err := f.db.Exec("DELETE FROM ai_documents WHERE object_id = ?", f.object).Error; err != nil {
				t.Fatal(err)
			}
		} else if err := f.db.Exec(`INSERT INTO ai_documents (id, object_id, status, pipeline_version, model_version)
			VALUES (?, ?, ?, 'test', 'test') ON CONFLICT (object_id) DO UPDATE SET status = EXCLUDED.status`,
			uuid.New(), f.object, want).Error; err != nil {
			t.Fatal(err)
		}
		_, children, err := reader.Children(f.ownerID, f.source.ID)
		if err != nil || len(children) != 1 {
			t.Fatalf("children=%v err=%v", children, err)
		}
		_, page, _, _, err := reader.ChildrenPage(ctx, f.ownerID, f.source.ID, "", 50, "")
		if err != nil || len(page) != 1 {
			t.Fatalf("page=%v err=%v", page, err)
		}
		file, err := reader.File(f.ownerID, f.file.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, got := range []FileView{children[0], page[0], file} {
			if got.AIStatus != nil {
				t.Fatalf("business read still depends on legacy AI status: %v", got.AIStatus)
			}

		}
	}

}

func TestAuthoritativeReadsObserveOtherReplicaMutations(t *testing.T) {
	f := newMoveFixture(t)
	reader := NewService(f.db)
	if _, _, err := reader.Children(f.ownerID, f.source.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.File(f.ownerID, f.file.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.MoveFile(f.ownerID, f.file.ID, f.target.ID, f.file.Version); err != nil {
		t.Fatal(err)
	}
	_, files, err := reader.Children(f.ownerID, f.source.ID)
	if err != nil || len(files) != 0 {
		t.Fatalf("source cache after another replica moved file: files=%+v error=%v", files, err)
	}
	file, err := reader.File(f.ownerID, f.file.ID)
	if err != nil || file.FolderID != f.target.ID {
		t.Fatalf("file cache after another replica moved file: file=%+v error=%v", file, err)
	}
}

func TestFileReadsCheckAuthoritativeVisibility(t *testing.T) {
	f := newMoveFixture(t)
	reader := NewService(f.db)
	if _, err := reader.File(f.ownerID, f.file.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.File(uuid.New(), f.file.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner read a cached file: %v", err)
	}
	if err := f.db.Exec("UPDATE file_objects SET status = 'deleting' WHERE id = ?", f.object).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := reader.File(f.ownerID, f.file.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cache authorized a non-ready object: %v", err)
	}
}
