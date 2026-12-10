package cachejobs

import (
	"github.com/11bronx11/bx_yunpan/backend/internal/readprotocol"
	"gorm.io/gorm"
	"time"
)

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
