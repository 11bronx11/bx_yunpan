package sharing

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/11bronx11/bx_yunpan/backend/internal/readversions"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/11bronx11/bx_yunpan/backend/internal/drive"
	"github.com/11bronx11/bx_yunpan/backend/internal/eventcontract"
	"github.com/11bronx11/bx_yunpan/backend/internal/identity"
	"github.com/11bronx11/bx_yunpan/backend/internal/objectstore"
	"github.com/11bronx11/bx_yunpan/backend/internal/outbox"
	"github.com/11bronx11/bx_yunpan/backend/internal/ownerepoch"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"
)

var (
	ErrNotFound      = errors.New("share not found")
	ErrConflict      = errors.New("share conflict")
	ErrInvalidInput  = errors.New("invalid share input")
	ErrQuotaExceeded = errors.New("share import quota exceeded")
	// Preserve errors.Is(err, ErrNotFound) for callers that only need to deny access.
	ErrSourceDeleted = fmt.Errorf("%w: source file deleted", ErrNotFound)
	ErrExpired       = fmt.Errorf("%w: share expired", ErrNotFound)
	ErrRevoked       = fmt.Errorf("%w: share revoked", ErrNotFound)
	ErrAccessExpired = fmt.Errorf("%w: access token expired", ErrNotFound)
)

type Share struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	OwnerID         uuid.UUID `gorm:"type:uuid"`
	FileEntryID     uuid.UUID `gorm:"type:uuid"`
	FileName        string
	MimeType        string
	SourceDeletedAt *time.Time
	KeyHash         []byte
	ExpiresAt       *time.Time
	RevokedAt       *time.Time
	Version         int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (Share) TableName() string { return "shares" }

type Import struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	ShareID         uuid.UUID `gorm:"type:uuid"`
	UserID          uuid.UUID `gorm:"type:uuid"`
	TargetFolderID  uuid.UUID `gorm:"type:uuid"`
	ImportedEntryID uuid.UUID `gorm:"type:uuid"`
	IdempotencyKey  string
	CreatedAt       time.Time
}

func (Import) TableName() string { return "share_imports" }

type Quota interface {
	AddLogicalUsage(*gorm.DB, uuid.UUID, int64) error
}

type Service struct {
	db        *gorm.DB
	drive     *drive.Service
	objects   *objectstore.Service
	quota     Quota
	secret    []byte
	accessTTL time.Duration
}

func NewService(db *gorm.DB, driveService *drive.Service, objects *objectstore.Service, quota Quota, cfg config.Sharing) *Service {
	return &Service{db: db, drive: driveService, objects: objects, quota: quota, secret: []byte(cfg.Secret), accessTTL: cfg.AccessTTL}
}

func (s *Service) Create(ownerID, fileID uuid.UUID, expiresAt *time.Time) (Share, string, error) {
	return s.CreateWithContext(context.Background(), ownerID, fileID, expiresAt)
}

func (s *Service) CreateWithContext(ctx context.Context, ownerID, fileID uuid.UUID, expiresAt *time.Time) (Share, string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return Share{}, "", err
	}
	key := base64.RawURLEncoding.EncodeToString(raw)
	share := Share{
		ID: uuid.Must(uuid.NewV7()), OwnerID: ownerID, FileEntryID: fileID,
		KeyHash: s.keyHash(key), ExpiresAt: expiresAt, Version: 1,
	}
	if err := readversions.Transaction(readversions.Database(ctx, s.db), func(tx *gorm.DB) error {
		// Serialize against source deletion; a cached FileView cannot authorize
		// creation after the source has been removed.
		if err := lockSource(tx, ownerID, fileID); err != nil {
			return err
		}
		var snapshot struct{ FileName, MimeType string }
		if err := tx.Raw(`SELECT e.name AS file_name, o.mime_type FROM file_entries e
            JOIN file_objects o ON o.id = e.object_id WHERE e.id = ? AND e.owner_id = ?`, fileID, ownerID).
			Scan(&snapshot).Error; err != nil {
			return err
		}
		share.FileName, share.MimeType = snapshot.FileName, snapshot.MimeType
		epoch, err := ownerepoch.Current(tx, ownerID)
		if err != nil {
			return err
		}
		if err := readversions.Mark(tx, "readable", readversions.Shares(ownerID)); err != nil {
			return err
		}
		now, err := databaseNow(tx)
		if err != nil {
			return err
		}
		if expiresAt != nil && !expiresAt.After(now) {
			return ErrInvalidInput
		}
		if err := tx.Create(&share).Error; err != nil {
			return err
		}
		return outbox.AddTyped(ctx, tx, eventcontract.EnvelopeInput{
			EventType: eventcontract.EventShareCreatedV1, AggregateID: share.ID, AggregateVersion: share.Version,
			Producer: "core-api", Payload: eventcontract.ShareCreatedV1{OwnerID: ownerID, ShareID: share.ID, FileEntryID: fileID, ExpiresAt: expiresAt, ACLEpoch: epoch.ACLEpoch},
		})
	}); err != nil {
		return Share{}, "", err
	}
	return share, key, nil
}

func (s *Service) List(ownerID uuid.UUID) ([]Share, error) {
	var shares []Share
	err := s.db.Where("owner_id = ?", ownerID).Order("created_at DESC").Find(&shares).Error
	return shares, err
}

func (s *Service) Get(ownerID, shareID uuid.UUID) (Share, error) {
	var share Share
	if err := s.db.Where("id = ? AND owner_id = ?", shareID, ownerID).First(&share).Error; err != nil {
		return Share{}, lookupError(err)
	}
	return share, nil
}

func (s *Service) Revoke(ownerID, shareID uuid.UUID) error {
	return s.RevokeWithContext(context.Background(), ownerID, shareID)
}

func (s *Service) RevokeWithContext(ctx context.Context, ownerID, shareID uuid.UUID, expected ...int64) error {
	return readversions.Transaction(readversions.Database(ctx, s.db), func(tx *gorm.DB) error {
		share, err := lockShareForMutation(tx, ownerID, shareID)
		if err != nil {
			return err
		}
		if len(expected) > 0 && share.Version != expected[0] {
			return ErrVersionConflict
		}
		epoch, err := ownerepoch.Current(tx, ownerID)
		if err != nil {
			return err
		}
		if err := readversions.Mark(tx, "readable", readversions.Shares(ownerID)); err != nil {
			return err
		}
		now, err := databaseNow(tx)
		if err != nil {
			return err
		}
		if validateShareAt(share, now) != nil {
			return ErrInactive
		}
		result := tx.Model(&share).Where("source_deleted_at IS NULL AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > clock_timestamp())").Updates(map[string]any{"revoked_at": now, "version": gorm.Expr("version + 1"), "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInactive
		}
		return outbox.AddTyped(ctx, tx, eventcontract.EnvelopeInput{
			EventType: eventcontract.EventShareRevokedV1, AggregateID: share.ID, AggregateVersion: share.Version + 1,
			Producer: "core-api", Payload: eventcontract.ShareRevokedV1{OwnerID: ownerID, ShareID: share.ID, RevokedAt: now, ACLEpoch: epoch.ACLEpoch},
		})
	})
}

func (s *Service) Resolve(key string) (Share, drive.FileView, string, time.Time, error) {
	return s.ResolveWithContext(context.Background(), key)
}

func (s *Service) ResolveWithContext(ctx context.Context, key string) (Share, drive.FileView, string, time.Time, error) {
	if len(key) != 22 {
		return Share{}, drive.FileView{}, "", time.Time{}, ErrNotFound
	}
	share, now, err := s.authorize(ctx, "key_hash = ?", s.keyHash(key), 0)
	if err != nil {
		return Share{}, drive.FileView{}, "", time.Time{}, err
	}
	file, err := s.drive.File(share.OwnerID, share.FileEntryID)
	if err != nil {
		return Share{}, drive.FileView{}, "", time.Time{}, ErrNotFound
	}
	expiresAt := now.Add(s.accessTTL)
	if share.ExpiresAt != nil && share.ExpiresAt.Before(expiresAt) {
		expiresAt = *share.ExpiresAt
	}
	token, err := s.signAccess(share.ID, expiresAt)
	return share, file, token, expiresAt, err
}

func (s *Service) Access(raw string) (Share, drive.FileView, error) {
	return s.AccessWithContext(context.Background(), raw)
}

func (s *Service) AccessWithContext(ctx context.Context, raw string) (Share, drive.FileView, error) {
	if len(raw) == 0 || len(raw) > 1024 {
		return Share{}, drive.FileView{}, ErrNotFound
	}
	claims, err := s.verifyAccess(raw)
	if err != nil {
		return Share{}, drive.FileView{}, ErrNotFound
	}
	share, _, err := s.authorize(ctx, "id = ?", claims.ShareID, claims.ExpiresAt)
	if err != nil {
		return Share{}, drive.FileView{}, err
	}
	file, err := s.drive.File(share.OwnerID, share.FileEntryID)
	if err != nil {
		return Share{}, drive.FileView{}, ErrNotFound
	}
	return share, file, nil
}

// Import 需要 ctx：事务里写 Outbox 时要注入当前 span context。
func (s *Service) Import(ctx context.Context, userID, shareID, targetFolderID uuid.UUID, idempotencyKey, accessToken string) (drive.FileView, error) {
	if len(idempotencyKey) == 0 || len(idempotencyKey) > 128 {
		return drive.FileView{}, ErrInvalidInput
	}
	if id, found, err := s.priorImport(ctx, userID, shareID, targetFolderID, idempotencyKey); err != nil {
		return drive.FileView{}, err
	} else if found {
		return s.drive.FileWithContext(ctx, userID, id)
	}
	share, source, err := s.AccessWithContext(ctx, accessToken)
	if err != nil {
		return drive.FileView{}, err
	}
	if share.ID != shareID || len(idempotencyKey) == 0 || len(idempotencyKey) > 128 {
		return drive.FileView{}, ErrNotFound
	}
	if _, err := s.drive.Folder(userID, targetFolderID); err != nil {
		return drive.FileView{}, ErrNotFound
	}
	object, err := s.objects.Get(source.ObjectID)
	if err != nil {
		return drive.FileView{}, ErrNotFound
	}
	var importedID uuid.UUID
	err = readversions.Transaction(readversions.Database(ctx, s.db), func(tx *gorm.DB) error {
		lockKey := "share:import:" + userID.String() + ":" + shareID.String() + ":" + idempotencyKey
		if err := dblock.Transaction(tx, lockKey); err != nil {
			return err
		}
		if err := dblock.Transaction(tx, "upload:object:"+object.SHA256+":"+strconv.FormatInt(object.SizeBytes, 10)); err != nil {
			return err
		}
		var sourceEntry drive.FileEntry
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ? AND owner_id = ? AND deleted_at IS NULL", share.FileEntryID, share.OwnerID).First(&sourceEntry).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSourceDeleted
			}
			return lookupError(err)
		}
		var current Share
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).First(&current, "id = ?", shareID).Error; err != nil {
			return lookupError(err)
		}
		now, err := databaseNow(tx)
		if err != nil {
			return err
		}
		claims, err := s.verifyAccess(accessToken)
		if err != nil {
			return ErrNotFound
		}
		if err := validateShareAt(current, now); err != nil {
			return err
		}
		if now.Unix() >= claims.ExpiresAt {
			return ErrAccessExpired
		}
		var prior Import
		err = tx.Where("user_id = ? AND share_id = ? AND idempotency_key = ?", userID, shareID, idempotencyKey).Take(&prior).Error
		if err == nil {
			if prior.TargetFolderID != targetFolderID {
				return ErrConflict
			}
			importedID = prior.ImportedEntryID
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		entry, err := s.drive.CreateFile(tx, userID, targetFolderID, object.ID, sourceEntry.Name)
		if err != nil {
			return err
		}
		importedID = entry.ID
		if err := s.objects.AddReference(tx, object.ID); err != nil {
			return err
		}
		epoch, err := ownerepoch.BumpContent(tx, userID)
		if err != nil {
			return err
		}
		if err := s.quota.AddLogicalUsage(tx, userID, object.SizeBytes); err != nil {
			if errors.Is(err, identity.ErrConflict) {
				return ErrQuotaExceeded
			}
			return err
		}
		row := Import{ID: uuid.Must(uuid.NewV7()), ShareID: share.ID, UserID: userID, TargetFolderID: targetFolderID, ImportedEntryID: entry.ID, IdempotencyKey: idempotencyKey}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if err := outbox.AddTyped(ctx, tx, eventcontract.EnvelopeInput{
			EventType: eventcontract.EventShareImportedV1, AggregateID: share.ID, AggregateVersion: current.Version,
			Producer: "core-api", Payload: eventcontract.ShareImportedV1{OwnerID: userID, ShareID: share.ID, FileEntryID: entry.ID, ObjectID: object.ID, ContentEpoch: epoch.ContentEpoch},
		}); err != nil {
			return err
		}
		return outbox.AddTyped(ctx, tx, eventcontract.EnvelopeInput{
			EventType: eventcontract.EventFileCreatedV1, AggregateID: entry.ID, AggregateVersion: entry.Version,
			Producer: "core-api", Payload: eventcontract.FileCreatedV1{OwnerID: userID, FileEntryID: entry.ID, ObjectID: object.ID, ContentEpoch: epoch.ContentEpoch},
		})
	})
	if err != nil {
		return drive.FileView{}, err
	}
	return s.drive.FileWithContext(ctx, userID, importedID)
}

func (s *Service) keyHash(key string) []byte {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(key))
	return mac.Sum(nil)
}

type accessClaims struct {
	ShareID   uuid.UUID `json:"share_id"`
	ExpiresAt int64     `json:"expires_at"`
}

func (s *Service) signAccess(shareID uuid.UUID, expiresAt time.Time) (string, error) {
	payload, err := json.Marshal(accessClaims{ShareID: shareID, ExpiresAt: expiresAt.Add(time.Second - time.Nanosecond).Unix()})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Service) verifyAccess(raw string) (accessClaims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return accessClaims{}, ErrNotFound
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(parts[0]))
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(signature, mac.Sum(nil)) {
		return accessClaims{}, ErrNotFound
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return accessClaims{}, ErrNotFound
	}
	var claims accessClaims
	if json.Unmarshal(payload, &claims) != nil || claims.ShareID == uuid.Nil || claims.ExpiresAt <= 0 {
		return accessClaims{}, ErrNotFound
	}
	return claims, nil
}

func validateShareAt(share Share, now time.Time) error {
	if share.SourceDeletedAt != nil {
		return ErrSourceDeleted
	}
	if share.RevokedAt != nil {
		return ErrRevoked
	}
	if share.ExpiresAt != nil && !share.ExpiresAt.After(now) {
		return ErrExpired
	}
	return nil
}

// clock_timestamp advances even while a transaction waits for a row lock.
// PostgreSQL is the authority for deadlines across API replicas.
func databaseNow(tx *gorm.DB) (time.Time, error) {
	var now time.Time
	err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error
	return now, err
}

// Authorization and edits serialize on the share row. The lock ends before
// streaming: an authorized transfer may finish after expiry or revocation.
func (s *Service) authorize(ctx context.Context, lookup string, value any, tokenExpiry int64) (Share, time.Time, error) {
	var share Share
	var now time.Time
	err := readversions.Transaction(readversions.Database(ctx, s.db), func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where(lookup, value).First(&share).Error; err != nil {
			return lookupError(err)
		}
		var err error
		now, err = databaseNow(tx)
		if err != nil {
			return err
		}
		if err := validateShareAt(share, now); err != nil {
			return err
		}
		if tokenExpiry != 0 && now.Unix() >= tokenExpiry {
			return ErrAccessExpired
		}
		return nil
	})
	return share, now, err
}
