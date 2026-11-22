package drive

import (
	"context"
	"errors"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"mime"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/11bronx11/bx_yunpan/backend/internal/eventcontract"
	"github.com/11bronx11/bx_yunpan/backend/internal/objectstore"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"github.com/11bronx11/bx_yunpan/backend/internal/ownerepoch"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/storageurl"
)

type LogicalUsage interface {
	RemoveLogicalUsage(*gorm.DB, uuid.UUID, int64) error
}

type FileManager struct {
	signingCalls atomic.Uint64
	drive        *Service
	objects      *objectstore.Service
	quota        LogicalUsage
	presigner    *storageurl.Presigner
	variant      PreviewVariant
	readURLTTL   time.Duration
}

type PreviewVariant interface {
	PreviewURL(context.Context, uuid.UUID) (string, time.Time, bool, error)
}

func NewFileManager(driveService *Service, objects *objectstore.Service, quota LogicalUsage, presigner *storageurl.Presigner, variant PreviewVariant, readURLTTL time.Duration) *FileManager {
	return &FileManager{drive: driveService, objects: objects, quota: quota, presigner: presigner, variant: variant, readURLTTL: readURLTTL}
}

func (m *FileManager) Get(ownerID, fileID uuid.UUID) (FileView, error) {
	return m.drive.File(ownerID, fileID)
}

func (m *FileManager) Rename(ownerID, fileID uuid.UUID, version int64, name string) (FileView, error) {
	return m.drive.RenameFile(ownerID, fileID, version, name)
}

func (m *FileManager) RenameWithContext(ctx context.Context, ownerID, fileID uuid.UUID, version int64, name string) (FileView, error) {
	return m.drive.RenameFileWithContext(ctx, ownerID, fileID, version, name)
}

func (m *FileManager) Move(ownerID, fileID, targetFolderID uuid.UUID, version int64) (FileView, error) {
	return m.drive.MoveFile(ownerID, fileID, targetFolderID, version)
}

func (m *FileManager) MoveWithContext(ctx context.Context, ownerID, fileID, targetFolderID uuid.UUID, version int64) (FileView, error) {
	return m.drive.MoveFileWithContext(ctx, ownerID, fileID, targetFolderID, version)
}

// Delete 需要 ctx：事务里写 Outbox 时要把当前 span context 一起注入，
// 让异步 GC 能续接同一条 trace。
func (m *FileManager) Delete(ctx context.Context, ownerID, fileID uuid.UUID, version int64) error {
	var folderID uuid.UUID
	err := readversions.Transaction(readversions.Database(ctx, m.drive.db), func(tx *gorm.DB) error {
		var snapshot FileEntry
		if err := tx.Where("id=? AND owner_id=?", fileID, ownerID).First(&snapshot).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var objectIdentity objectstore.Object
		err := tx.First(&objectIdentity, "id=?", snapshot.ObjectID).Error
		if err != nil {
			return err
		}
		if err := dblock.Transaction(tx, "upload:object:"+objectIdentity.SHA256+":"+strconv.FormatInt(objectIdentity.SizeBytes, 10)); err != nil {
			return err
		}
		var entry FileEntry
		// Lock order shared with sharing: source entry, then share rows, then
		// object, owner epochs, quota. Include tombstones for idempotent retries.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_id = ?", fileID, ownerID).First(&entry).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return ErrNotFound
			}
			return err
		}
		if entry.DeletedAt != nil {
			folderID = entry.FolderID
			return nil
		}
		if entry.Version != version {
			return ErrConflict
		}
		folderID = entry.FolderID
		object, err := m.objects.GetWith(tx, entry.ObjectID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := tx.Model(&entry).Updates(map[string]any{"deleted_at": now, "version": gorm.Expr("version + 1"), "updated_at": now}).Error; err != nil {
			return err
		}
		// Mark every historical share in the same transaction as the source
		// tombstone. Snapshot metadata stays intact; only the first delete writes.
		shareUpdate := tx.Exec(`UPDATE shares SET source_deleted_at = ?,
			version = version + 1, updated_at = ?
			WHERE file_entry_id = ? AND owner_id = ? AND source_deleted_at IS NULL`,
			now, now, fileID, ownerID)
		if shareUpdate.Error != nil {
			return shareUpdate.Error
		}
		if shareUpdate.RowsAffected > 0 {
			if err := readversions.Mark(tx, "readable", readversions.Shares(ownerID)); err != nil {
				return err
			}
		}
		remaining, err := m.objects.ReleaseReference(tx, entry.ObjectID)
		if err != nil {
			return err
		}
		epoch, err := ownerepoch.BumpContent(tx, ownerID)
		if err != nil {
			return err
		}
		if err := m.quota.RemoveLogicalUsage(tx, ownerID, object.SizeBytes); err != nil {
			return err
		}
		if err := readversions.Mark(tx, "readable", readversions.Directory(ownerID, folderID)); err != nil {
			return err
		}
		if err := readversions.Mark(tx, "deleted", readversions.File(ownerID, fileID)); err != nil {
			return err
		}
		if err := outbox.AddTyped(ctx, tx, eventcontract.EnvelopeInput{
			EventType: eventcontract.EventFileDeletedV1, AggregateID: entry.ID, AggregateVersion: entry.Version + 1,
			Producer: "core-api", Payload: eventcontract.FileDeletedV1{OwnerID: ownerID, FileEntryID: entry.ID, ObjectID: entry.ObjectID, TombstoneAt: now, ContentEpoch: epoch.ContentEpoch},
		}); err != nil {
			return err
		}
		if remaining == 0 {
			// ReleaseReference advances the object aggregate version. Read it back
			// so the GC command fences against the committed version.
			if err := tx.First(&object, "id = ?", object.ID).Error; err != nil {
				return err
			}
			return outbox.AddTyped(ctx, tx, eventcontract.EnvelopeInput{
				EventType: eventcontract.EventObjectGCRequestedV1, AggregateID: object.ID, AggregateVersion: object.Version,
				Producer: "core-api", Payload: eventcontract.ObjectGCRequestedV1{ObjectID: object.ID},
			})
		}
		return nil
	})
	return err
}

func (m *FileManager) DownloadURL(ctx context.Context, ownerID, fileID uuid.UUID) (string, time.Time, error) {
	file, err := m.drive.File(ownerID, fileID)
	if err != nil {
		return "", time.Time{}, err
	}
	object, err := m.objects.Get(file.ObjectID)
	if err != nil {
		return "", time.Time{}, ErrNotFound
	}
	expiresAt := time.Now().UTC().Add(m.readURLTTL)
	params := url.Values{"response-content-disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": file.Name})}}
	m.signingCalls.Add(1)
	presigned, err := m.presigner.PresignedGetObject(ctx, object.Bucket, object.ObjectKey, m.readURLTTL, params)
	if err != nil {
		return "", time.Time{}, err
	}
	return presigned.String(), expiresAt, nil
}

func (m *FileManager) Preview(ctx context.Context, ownerID, fileID uuid.UUID) (string, string, time.Time, error) {
	file, err := m.drive.File(ownerID, fileID)
	if err != nil {
		return "", "", time.Time{}, err
	}
	kind := previewKind(file.MimeType)
	if kind == "unsupported" {
		return kind, "", time.Time{}, nil
	}
	object, err := m.objects.Get(file.ObjectID)
	if err != nil {
		return "", "", time.Time{}, err
	}
	expiresAt := time.Now().UTC().Add(m.readURLTTL)
	if kind == "image" {
		if m.variant != nil {
			if value, variantExpiry, ok, variantErr := m.variant.PreviewURL(ctx, file.ObjectID); variantErr != nil {
				return "", "", time.Time{}, variantErr
			} else if ok && value != "" {
				return kind, value, variantExpiry, nil
			}
		}
		// Directory listings load previews automatically. Falling back to an
		// original image here can make the browser decode hundreds of megapixels.
		return "unsupported", "", time.Time{}, nil
	}
	contentType := file.MimeType
	if kind == "text" {
		contentType = "text/plain; charset=utf-8"
	}
	params := url.Values{"response-content-type": {contentType}, "response-content-disposition": {"inline"}}
	m.signingCalls.Add(1)
	presigned, err := m.presigner.PresignedGetObject(ctx, object.Bucket, object.ObjectKey, m.readURLTTL, params)
	if err != nil {
		return "", "", time.Time{}, err
	}
	return kind, presigned.String(), expiresAt, nil
}

func previewKind(mimeType string) string {
	switch mimeType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return "image"
	case "application/pdf":
		return "pdf"
	default:
		if strings.HasPrefix(mimeType, "text/") {
			return "text"
		}
		return "unsupported"
	}
}

// SignatureCount exposes bounded aggregate instrumentation without file labels.
func (m *FileManager) SignatureCount() uint64 { return m.signingCalls.Load() }
