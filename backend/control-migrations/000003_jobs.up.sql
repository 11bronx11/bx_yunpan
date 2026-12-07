BEGIN;

CREATE TABLE ai_job_aggregates (
    job_id uuid NOT NULL,
    revision bigint NOT NULL DEFAULT 0,
    requested_targets jsonb NOT NULL,
    outcomes jsonb NOT NULL DEFAULT '{}'::jsonb,
    finish_task_id uuid,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ai_job_aggregates_pkey PRIMARY KEY (job_id)
);

CREATE TABLE ai_job_task_links (
    job_id uuid NOT NULL,
    task_id uuid NOT NULL,
    target text NOT NULL,
    required boolean NOT NULL,
    requested_identity text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    completion_refs jsonb NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT ai_job_task_links_pkey PRIMARY KEY (job_id, task_id, target)
);

ALTER TABLE ONLY ai_job_aggregates
    ADD CONSTRAINT ai_job_aggregates_finish_task_id_fkey FOREIGN KEY (finish_task_id) REFERENCES tasks(id);

ALTER TABLE ONLY ai_job_task_links
    ADD CONSTRAINT ai_job_task_links_task_id_fkey FOREIGN KEY (task_id) REFERENCES tasks(id);

COMMIT;
