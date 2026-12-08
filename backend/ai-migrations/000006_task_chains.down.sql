BEGIN;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM ai_jobs) OR EXISTS (SELECT 1 FROM ai_retire_receipts)
       OR EXISTS (SELECT 1 FROM ai_task_outbox) THEN
        RAISE EXCEPTION 'AI task chain data must be retained after accepting requests';
    END IF;
END;
$$;

DROP VIEW ai_published_jobs;
DROP TABLE ai_job_stages, ai_jobs, ai_task_outbox, ai_retire_receipts;

COMMIT;
