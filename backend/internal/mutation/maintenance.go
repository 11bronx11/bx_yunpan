package mutation

import (
	"context"
	"errors"
	"gorm.io/gorm"
)

// Maintain removes expired replay payloads in bounded batches. Identity and
// request-digest barriers are never deleted or made executable again.
func Maintain(ctx context.Context, db *gorm.DB, rows int) error {
	if rows < 1 || rows > 1000 {
		return errors.New("invalid receipt maintenance batch")
	}
	return db.WithContext(ctx).Exec(`WITH due AS (
      SELECT owner_id,idempotency_key FROM client_mutation_receipts
      WHERE expires_at<=clock_timestamp() AND (result IS NOT NULL OR sensitive_result_ciphertext IS NOT NULL)
      ORDER BY expires_at LIMIT ? FOR UPDATE SKIP LOCKED
    ) UPDATE client_mutation_receipts r SET result=NULL,sensitive_result_ciphertext=NULL
      FROM due WHERE r.owner_id=due.owner_id AND r.idempotency_key=due.idempotency_key`, rows).Error
}
