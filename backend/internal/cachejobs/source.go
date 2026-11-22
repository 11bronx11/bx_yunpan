package cachejobs

import (
	"context"
	"encoding/json"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"gorm.io/gorm"
	"time"
)

func PlanAI(ctx context.Context, e asynccontrol.Event) ([]asynccontrol.Spec, error) {
	var b readprotocol.Bundle
	if e.EventType != readprotocol.Event || json.Unmarshal(e.Payload, &b) != nil || b.Validate() != nil || b.Source != "ai" {
		return nil, asynccontrol.ErrInvalid
	}
	key := "cache.ai.version.publish:" + e.ID.String()
	return []asynccontrol.Spec{{Kind: "cache.ai.version.publish", SemanticKey: key, OwnerKey: "ai-cache:" + b.Scopes[0].OwnerID.String(), ResourceKey: key, ShardKey: key, Input: json.RawMessage(e.Payload)}}, nil
}
func ObserveAI(tx *gorm.DB, s readprotocol.Scope, ttl time.Duration) (readprotocol.Evidence, error) {
	var row struct {
		Revision   string
		ObservedAt time.Time
	}
	q := tx.Raw("SELECT revision::text AS revision,statement_timestamp() AS observed_at FROM ai_published_read_versions WHERE object_id=?", s.ResourceID).Scan(&row)
	if q.Error != nil {
		return readprotocol.Evidence{}, q.Error
	}
	if q.RowsAffected != 1 {
		return readprotocol.Evidence{}, gorm.ErrRecordNotFound
	}
	return readprotocol.Evidence{Scope: s, Revision: row.Revision, State: "readable", Identity: s.ResourceID.String(), ObservedAt: row.ObservedAt, ValidUntil: row.ObservedAt.Add(ttl)}, nil
}

// MaintainAIEvents uses ONLY the AI source's accepted position. A business
// source xid/seq cannot authorize AI outbox deletion, even on one PG instance.
func MaintainAIEvents(ctx context.Context, write *gorm.DB, control *asynccontrol.Store, rows int, retention time.Duration) error {
	if rows < 1 || rows > 1000 || retention <= 0 {
		return asynccontrol.ErrInvalid
	}
	var position struct {
		XID string `gorm:"column:xid"`
		Seq int64
	}
	if err := control.DB.WithContext(ctx).Raw("SELECT last_xid::text AS xid,last_seq AS seq FROM relay_positions WHERE source='ai-cache-primary'").Scan(&position).Error; err != nil {
		return err
	}
	if position.XID == "" {
		return nil
	}
	return write.WithContext(ctx).Exec(`DELETE FROM ai_cache_projection_outbox WHERE id IN (
      SELECT id FROM ai_cache_projection_outbox WHERE (event_xid,seq)<=(?::xid8,?)
      AND event_xid<pg_snapshot_xmin(pg_current_snapshot()) AND created_at<clock_timestamp()-(?*interval '1 millisecond')
      ORDER BY event_xid,seq LIMIT ?)`, position.XID, position.Seq, retention.Milliseconds(), rows).Error
}
