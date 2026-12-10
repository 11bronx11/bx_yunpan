package asynccontrol

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

func (s *Store) Maintain(ctx context.Context, limit int, retention time.Duration) error {
	if s.ProtocolVersion == 3 {
		return s.maintainDirect(ctx, limit, retention)
	}
	// Keep compact semantic identities, source relationships, budgets, receipts
	// and stops forever. Only completed detail payloads are bounded here.
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DELETE FROM executions WHERE (task_id,generation) IN (
   SELECT e.task_id,e.generation FROM executions e JOIN tasks t ON t.id=e.task_id
   WHERE e.finished_at<clock_timestamp()-(?*interval '1 millisecond')
   AND t.state IN ('done') ORDER BY e.finished_at LIMIT ?
  )`, retention.Milliseconds(), limit).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE results SET body='{"archived":true}'::jsonb WHERE id IN (
   SELECT r.id FROM results r JOIN tasks t ON t.id=r.task_id WHERE r.committed_at<clock_timestamp()-(?*interval '1 millisecond')
   AND t.state IN ('done') AND r.body<>'{"archived":true}'::jsonb ORDER BY r.committed_at LIMIT ?
  )`, retention.Milliseconds(), limit).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE tasks SET input='{"archived":true}'::jsonb,trace='{}'::jsonb WHERE id IN (
 SELECT id FROM tasks WHERE state IN ('done') AND updated_at<clock_timestamp()-(?*interval '1 millisecond') AND input<>'{"archived":true}'::jsonb ORDER BY updated_at LIMIT ?
 )`, retention.Milliseconds(), limit).Error; err != nil {
			return err
		}
		// Keep the event identity, digest, frozen subscription identities and source
		// links. Never archive input needed by pending, stopped or unreported work.
		return tx.Exec(`UPDATE event_inbox SET payload='{"archived":true}'::jsonb,plan=jsonb_build_object('archived',true,'subscriptions',COALESCE((SELECT jsonb_agg(jsonb_build_object('task_id',t.id,'kind',t.kind,'input_digest',t.input_digest)) FROM task_sources s JOIN tasks t ON t.id=s.task_id WHERE s.source_key='event:'||event_inbox.id::text),'[]'::jsonb)) WHERE id IN (
 SELECT e.id FROM event_inbox e WHERE e.status='accepted' AND e.created_at<clock_timestamp()-(?*interval '1 millisecond') AND e.payload<>'{"archived":true}'::jsonb
 AND NOT EXISTS(SELECT 1 FROM task_sources s JOIN tasks t ON t.id=s.task_id WHERE s.source_key='event:'||e.id::text AND t.state NOT IN ('done')) ORDER BY e.created_at LIMIT ?
 )`, retention.Milliseconds(), limit).Error
	})
}

func (s *Store) CheckSchema(ctx context.Context) error {
	var ready bool
	err := s.DB.WithContext(ctx).Raw(`SELECT
		EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('tasks')
			AND attname='receipt_check_deadline' AND NOT attisdropped)
		AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('tasks')
			AND attname='failure_reason' AND NOT attisdropped)
			AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('tasks')
				AND attname='reroute_pending' AND NOT attisdropped)
		AND NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('tasks')
			AND attname='protocol_version' AND NOT attisdropped)
		AND EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid=to_regclass('tasks')
			AND attname='chain_id' AND attnotnull AND NOT attisdropped)
		AND to_regclass('task_chains') IS NOT NULL`).Scan(&ready).Error
	if err != nil {
		return err
	}
	if !ready {
		return errors.New("run the control database migrations before starting workers")
	}
	return nil
}

func (s *Store) CheckProtocol(ctx context.Context) error {
	var protocol string
	if err := s.DB.WithContext(ctx).Table("control_settings").Select("value").Where("key='coordination_protocol'").Scan(&protocol).Error; err != nil {
		return err
	}
	if protocol != fmt.Sprintf("v%d", s.ProtocolVersion) {
		return fmt.Errorf("control schema protocol is %q, expected %s", protocol, fmt.Sprintf("v%d", s.ProtocolVersion))
	}
	return nil
}
