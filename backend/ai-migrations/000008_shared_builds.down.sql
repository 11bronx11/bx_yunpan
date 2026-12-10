BEGIN;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM ai_jobs j JOIN ai_jobs b ON b.id=j.build_job_id
        WHERE b.status NOT IN ('succeeded','partial_success','failed')
    ) THEN
        RAISE EXCEPTION 'wait for shared index builds to finish before rolling back';
    END IF;
END;
$$;

DROP VIEW ai_published_jobs;
CREATE VIEW ai_published_jobs AS
SELECT id,owner_id,file_id,object_id,content_generation,status,progress,error_code,error_message,
       requested_targets,capability_outcomes,result_version_refs
FROM ai_jobs WHERE owner_id IS NOT NULL;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_query') THEN
        GRANT SELECT ON ai_published_jobs TO yunpan_ai_query;
    END IF;
END;
$$;

WITH results AS (
    SELECT j.id,b.error_code,b.error_message,
           COALESCE(jsonb_object_agg(t.target,b.capability_outcomes->t.target)
               FILTER (WHERE b.capability_outcomes ? t.target),'{}'::jsonb) AS outcomes,
           COALESCE(jsonb_object_agg(t.target,b.result_version_refs->t.target)
               FILTER (WHERE b.result_version_refs ? t.target),'{}'::jsonb) AS refs,
           count(*) FILTER (WHERE b.capability_outcomes->>t.target='succeeded') AS succeeded,
           count(*) AS requested
    FROM ai_jobs j JOIN ai_jobs b ON b.id=j.build_job_id
    CROSS JOIN LATERAL jsonb_array_elements_text(j.requested_targets) t(target)
    GROUP BY j.id,b.id
)
UPDATE ai_jobs j SET progress=100,
    status=CASE WHEN r.succeeded=r.requested THEN 'succeeded' WHEN r.succeeded>0 THEN 'partial_success' ELSE 'failed' END,
    error_code=CASE WHEN r.succeeded<r.requested THEN COALESCE(r.error_code,'ai.reprocess_failed') END,
    error_message=CASE WHEN r.succeeded<r.requested THEN r.error_message END,
    capability_outcomes=r.outcomes,result_version_refs=r.refs
FROM results r WHERE r.id=j.id;

DROP INDEX ai_jobs_object_running;
ALTER TABLE ai_jobs DROP COLUMN build_job_id;

COMMIT;
