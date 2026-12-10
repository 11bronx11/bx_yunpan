BEGIN;

ALTER TABLE ai_jobs ADD COLUMN build_job_id uuid REFERENCES ai_jobs(id),
    ADD CHECK (build_job_id IS NULL OR build_job_id <> id);

CREATE INDEX ai_jobs_object_running ON ai_jobs(object_id,content_generation,created_at DESC,id)
    WHERE status IN ('pending','running');

CREATE OR REPLACE VIEW ai_published_jobs AS
SELECT j.id,j.owner_id,j.file_id,j.object_id,j.content_generation,
       COALESCE(b.status,j.status) AS status,COALESCE(b.progress,j.progress) AS progress,
       COALESCE(b.error_code,j.error_code) AS error_code,COALESCE(b.error_message,j.error_message) AS error_message,
       j.requested_targets,COALESCE(b.capability_outcomes,j.capability_outcomes) AS capability_outcomes,
       COALESCE(b.result_version_refs,j.result_version_refs) AS result_version_refs,
       j.build_job_id IS NOT NULL AS shared_build
FROM ai_jobs j LEFT JOIN ai_jobs b ON b.id=j.build_job_id
WHERE j.owner_id IS NOT NULL;

COMMIT;
