package asynccontrol

import (
	"context"
	"time"

	"gorm.io/gorm"
)

func (s *Store) maintainDirect(ctx context.Context, limit int, retention time.Duration) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := tx.Exec(`UPDATE tasks SET input='{"archived":true}'::jsonb,trace='{}'::jsonb WHERE id IN (
 SELECT id FROM tasks WHERE state='done' AND (queue<>'core-rpc' OR outcome='succeeded')
 AND (chain_id IS NULL OR NOT EXISTS (SELECT 1 FROM tasks sibling WHERE sibling.chain_id=tasks.chain_id AND sibling.state IN ('waiting','pending','running'))) AND updated_at<clock_timestamp()-(?*interval '1 millisecond') AND input<>'{"archived":true}'::jsonb ORDER BY updated_at LIMIT ?
 )`, retention.Milliseconds(), limit).Error; e != nil {
			return e
		}
		return tx.Exec(`UPDATE event_inbox SET payload='{"archived":true}'::jsonb,plan=jsonb_build_object('archived',true) WHERE id IN (
 SELECT e.id FROM event_inbox e WHERE e.status='accepted' AND e.created_at<clock_timestamp()-(?*interval '1 millisecond') AND e.payload<>'{"archived":true}'::jsonb
 AND NOT EXISTS(SELECT 1 FROM task_sources s JOIN tasks t ON t.id=s.task_id WHERE s.source_key='event:'||e.id::text AND t.state<>'done') ORDER BY e.created_at LIMIT ?
 )`, retention.Milliseconds(), limit).Error
	})
}
