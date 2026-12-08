package asyncjobs

import (
	"context"
	"encoding/json"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asyncprotocol"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScanExpiry is the only online business scan in the new core. It reads a
// bounded keyset and reliably ensures coordination commands in the control DB.
func ScanExpiry(ctx context.Context, s *asynccontrol.Store, business *gorm.DB, token uuid.UUID, limit int) error {
	name := "upload-expiry"
	if err := s.DB.WithContext(ctx).Exec("INSERT INTO scan_positions(name) VALUES(?) ON CONFLICT DO NOTHING", name).Error; err != nil {
		return err
	}
	var p struct {
		CursorTime time.Time
		CursorID   uuid.UUID
	}
	if err := s.DB.WithContext(ctx).Table("scan_positions").Where("name=?", name).Scan(&p).Error; err != nil {
		return err
	}
	var rows []struct {
		ID, UserID uuid.UUID
		ExpiresAt  time.Time
	}
	if err := business.WithContext(ctx).Raw(`SELECT id,user_id,expires_at FROM upload_sessions WHERE status IN ('initializing','created','uploading') AND expires_at<=clock_timestamp() AND (expires_at,id)>(?,?) ORDER BY expires_at,id LIMIT ?`, p.CursorTime, p.CursorID, limit).Scan(&rows).Error; err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var valid int64
		if err := tx.Raw("SELECT count(*) FROM module_leases WHERE name='expiry-scan' AND token=? AND lease_until>clock_timestamp()", token).Scan(&valid).Error; err != nil {
			return err
		}
		if valid != 1 {
			return asynccontrol.ErrLost
		}
		for _, row := range rows {
			input, _ := json.Marshal(asyncprotocol.Input{SessionID: row.ID, OwnerID: row.UserID})
			spec := asynccontrol.Spec{Kind: "upload.expire", SemanticKey: "upload.expire:" + row.ID.String(), OwnerKey: "owner:" + row.UserID.String(), ResourceKey: "session:" + row.ID.String(), ShardKey: "owner:" + row.UserID.String(), Input: input, NotBefore: row.ExpiresAt}
			task, err := s.EnsureTx(tx, spec, "scan:"+row.ID.String())
			if err != nil {
				return err
			}
			if asynccontrol.Terminal(task.State) {
				if err := s.QuarantineTx(tx, "expiry-contradiction:"+row.ID.String(), &task.ID, "terminal expiry task but session is still eligible", input); err != nil {
					return err
				}
			}
		}
		if len(rows) < limit {
			return expiryPosition(tx.Exec("UPDATE scan_positions SET cursor_time='epoch',cursor_id=?,updated_at=clock_timestamp() WHERE name=? AND EXISTS(SELECT 1 FROM module_leases WHERE name='expiry-scan' AND token=? AND lease_until>clock_timestamp())", uuid.Nil, name, token))
		}
		last := rows[len(rows)-1]
		return expiryPosition(tx.Exec("UPDATE scan_positions SET cursor_time=?,cursor_id=?,updated_at=clock_timestamp() WHERE name=? AND EXISTS(SELECT 1 FROM module_leases WHERE name='expiry-scan' AND token=? AND lease_until>clock_timestamp())", last.ExpiresAt, last.ID, name, token))
	})
}

func expiryPosition(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return asynccontrol.ErrLost
	}
	return nil
}
