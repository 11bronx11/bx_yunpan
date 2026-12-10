BEGIN;

-- Historical job and intent data is retained outside the live schema. Empty
-- installations have no archive or obsolete job tables.
DO $$
DECLARE archive_schema text := current_schema()||'_legacy_jobs';
BEGIN
    LOCK TABLE async_tasks, ai_job_requests, ai_resource_intents IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT 1 FROM async_tasks) OR EXISTS (SELECT 1 FROM ai_job_requests)
       OR EXISTS (SELECT 1 FROM ai_resource_intents) THEN
        EXECUTE format('CREATE SCHEMA %I',archive_schema);
        EXECUTE format('ALTER TABLE ai_job_requests SET SCHEMA %I',archive_schema);
        EXECUTE format('ALTER TABLE async_tasks SET SCHEMA %I',archive_schema);
        EXECUTE format('ALTER TABLE ai_resource_intents SET SCHEMA %I',archive_schema);
        -- Archived job state must survive subsequent user deletion.
        EXECUTE format('ALTER TABLE %I.async_tasks DROP CONSTRAINT async_tasks_owner_id_fkey',archive_schema);
        EXECUTE format('ALTER TABLE %I.ai_resource_intents DROP CONSTRAINT ai_resource_intents_object_id_fkey',archive_schema);
    ELSE
        DROP TABLE ai_job_requests, ai_resource_intents, async_tasks;
    END IF;
END;
$$;

COMMIT;
