package main

import (
	"database/sql"
	"fmt"
)

// alignSchema reconciles databases that already ran the previous baselines.
// The ordinary migrations describe only the schema used by a new database.
func alignSchema(db *sql.DB, lane string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("SET LOCAL lock_timeout='5s'"); err != nil {
		return err
	}
	switch lane {
	case "business":
		err = alignReceipts(tx, "async_commit_receipts", `CREATE UNIQUE INDEX async_receipt_task ON async_commit_receipts(task_id) WHERE task_id IS NOT NULL`)
	case "control":
		err = alignControl(tx)
	case "ai":
		err = alignAI(tx)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func hasColumn(tx *sql.Tx, table, column string) (bool, error) {
	var exists bool
	err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid=to_regclass(format('%I.%I', current_schema(), $1::text))
		  AND attname=$2 AND NOT attisdropped)`, table, column).Scan(&exists)
	return exists, err
}

func alignReceipts(tx *sql.Tx, table, index string) error {
	old, err := hasColumn(tx, table, "protocol_version")
	if err != nil || !old {
		return err
	}
	// Dropping the column also drops the old partial index that used it.
	if _, err := tx.Exec("ALTER TABLE " + table + " DROP COLUMN protocol_version"); err != nil {
		return err
	}
	_, err = tx.Exec(index)
	return err
}

func alignControl(tx *sql.Tx) error {
	old, err := hasColumn(tx, "control_settings", "key")
	if err != nil || !old {
		return err
	}
	if _, err := tx.Exec("LOCK TABLE control_settings IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	var valid bool
	// Older schedulers kept their result delivery cursor in result_turn.
	// It can remain after cutover because it carries no task or handover state.
	err = tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM control_settings WHERE key='coordination_protocol' AND value='v3')
		AND NOT EXISTS (SELECT 1 FROM control_settings WHERE
			key NOT IN ('coordination_protocol','legacy_import_complete','legacy_cutover_pending','layout_version','shards','v3_contract','result_turn')
			OR (key='legacy_cutover_pending' AND value<>'false'))`).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("control database has unfinished coordination state")
	}
	hasTasks, err := hasColumn(tx, "tasks", "protocol_version")
	if err != nil {
		return err
	}
	if hasTasks {
		if _, err := tx.Exec("LOCK TABLE tasks IN ACCESS EXCLUSIVE MODE"); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT NOT EXISTS (SELECT 1 FROM tasks WHERE protocol_version<>3)").Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("control database contains tasks from an earlier schema")
		}
		if _, err := tx.Exec(`
			DROP TRIGGER IF EXISTS coordination_writer ON tasks;
			DROP FUNCTION IF EXISTS fence_coordination_writer();
			ALTER TABLE tasks DROP COLUMN protocol_version;

			DROP INDEX IF EXISTS tasks_retention;
			CREATE INDEX tasks_retention ON tasks(updated_at,id) WHERE state='done';
			CREATE INDEX tasks_execute_deadline ON tasks(deadline,id) WHERE state='pending' AND phase='execute';
			CREATE INDEX tasks_exhausted_budget ON tasks(id) WHERE state='pending'
				AND ((phase='execute' AND attempts>=max_attempts)
				     OR (dispatch_state IN ('pending','publishing') AND dispatches>=max_dispatches));
			CREATE INDEX tasks_publish_due ON tasks(queue,dispatch_not_before,id)
				WHERE state='pending' AND dispatch_state IN ('pending','publishing');
			CREATE INDEX tasks_receipt_deadline ON tasks(receipt_check_deadline,id) WHERE state='pending' AND phase='reconcile';
			CREATE INDEX tasks_running ON tasks(lease_until,id) WHERE state='running'
		`); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DROP TABLE control_settings")
	return err
}

func alignAI(tx *sql.Tx) error {
	old, err := hasColumn(tx, "ai_objects", "writer_protocol")
	if err != nil {
		return err
	}
	if old {
		if _, err := tx.Exec("LOCK TABLE ai_objects IN ACCESS EXCLUSIVE MODE"); err != nil {
			return err
		}
		var valid bool
		if err := tx.QueryRow("SELECT NOT EXISTS (SELECT 1 FROM ai_objects WHERE writer_protocol<>3)").Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("AI database contains objects from an earlier schema")
		}
		if _, err := tx.Exec(`
			DROP TRIGGER IF EXISTS ai_object_writer ON ai_objects;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_capability_status;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_sources;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_content_versions;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_embedding_sets;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_summaries;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_projection_states;
			DROP TRIGGER IF EXISTS ai_content_writer ON ai_orphan_projections;
			DROP FUNCTION IF EXISTS fence_ai_object_writer();
			DROP FUNCTION IF EXISTS fence_ai_publication_writer();
			DROP FUNCTION IF EXISTS fence_ai_content_writer();
			ALTER TABLE ai_objects DROP COLUMN writer_protocol
		`); err != nil {
			return err
		}
	}
	return alignReceipts(tx, "ai_commit_receipts", `CREATE UNIQUE INDEX ai_receipt_task ON ai_commit_receipts(task_id) WHERE object_id IS NOT NULL`)
}
