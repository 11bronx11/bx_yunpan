BEGIN;
DROP TRIGGER capture_core_outbox_task_context ON outbox_events;
DROP FUNCTION capture_core_outbox_task_context();
DROP FUNCTION core_outbox_task_context(text,uuid,jsonb);
DROP TABLE upload_expiry_scan;
ALTER TABLE outbox_events DROP COLUMN task_context;
COMMIT;
