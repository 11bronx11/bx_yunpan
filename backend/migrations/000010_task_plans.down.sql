BEGIN;
DROP VIEW core_cache_receipts;
CREATE TABLE cache_projection_receipts (
    task_id uuid PRIMARY KEY, semantic_key text NOT NULL, protocol_version integer NOT NULL,
    input_digest text NOT NULL, source text NOT NULL CHECK (source='core'), outcome text NOT NULL,
    covered_scopes jsonb NOT NULL, completed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO cache_projection_receipts(task_id,semantic_key,protocol_version,input_digest,source,outcome,covered_scopes,completed_at)
SELECT task_id,semantic_key,3,input_digest,'core',outcome,result_refs->'covered_scopes',created_at
FROM async_commit_receipts WHERE effect_kind='cache.version.publish';
DELETE FROM async_commit_receipts WHERE effect_kind='cache.version.publish';
ALTER TABLE async_commit_receipts DROP COLUMN result_refs;
DROP TRIGGER capture_core_outbox_task_plan ON outbox_events;
DROP FUNCTION capture_core_outbox_task_plan();
DROP FUNCTION core_outbox_task_plan(uuid,text,uuid,jsonb,jsonb,timestamptz,timestamptz);
ALTER TABLE outbox_events DROP COLUMN task_plan, ADD COLUMN task_context jsonb;
CREATE TRIGGER capture_core_outbox_task_context
BEFORE INSERT ON outbox_events FOR EACH ROW
WHEN (NEW.event_type IN ('storage.operation_recover.v1','upload.operation_recover.v1',
    'object.verify_requested.v1','object.ready.v1','media.thumbnail_requested.v1','object.gc_requested.v1'))
EXECUTE FUNCTION capture_core_outbox_task_context();
UPDATE outbox_events SET task_context=core_outbox_task_context(event_type,aggregate_id,payload)
WHERE event_type IN ('storage.operation_recover.v1','upload.operation_recover.v1',
    'object.verify_requested.v1','object.ready.v1','media.thumbnail_requested.v1','object.gc_requested.v1');
COMMIT;
