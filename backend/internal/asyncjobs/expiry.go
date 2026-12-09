package asyncjobs

import (
	"context"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/upload"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScanExpiry replenishes missing expiry requests through the Core outbox.
func ScanExpiry(ctx context.Context, business *gorm.DB, limit int) error {
	return business.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p struct {
			CursorTime time.Time
			CursorID   uuid.UUID
		}
		if err := tx.Raw("SELECT cursor_time,cursor_id FROM upload_expiry_scan WHERE singleton FOR UPDATE").Scan(&p).Error; err != nil {
			return err
		}
		var rows []struct {
			ID, UserID uuid.UUID
			ExpiresAt  time.Time
		}
		if err := tx.Raw(`SELECT id,user_id,expires_at FROM upload_sessions
 WHERE status IN ('initializing','created','uploading') AND expires_at<=clock_timestamp()
 AND (expires_at,id)>(?,?) ORDER BY expires_at,id LIMIT ?`, p.CursorTime, p.CursorID, limit).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if err := upload.RequestExpiry(ctx, tx, row.ID, row.UserID, row.ExpiresAt); err != nil {
				return err
			}
		}
		if len(rows) < limit {
			return tx.Exec("UPDATE upload_expiry_scan SET cursor_time='epoch',cursor_id=? WHERE singleton", uuid.Nil).Error
		}
		last := rows[len(rows)-1]
		return tx.Exec("UPDATE upload_expiry_scan SET cursor_time=?,cursor_id=? WHERE singleton", last.ExpiresAt, last.ID).Error
	})
}
