BEGIN;

CREATE TABLE ai_jobs (
    id uuid PRIMARY KEY,
    owner_id uuid,
    file_id uuid,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    request_digest text NOT NULL,
    requested_targets jsonb NOT NULL,
    plan_input jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL DEFAULT 'pending',
    progress integer NOT NULL DEFAULT 0,
    error_code text,
    error_message text,
    capability_outcomes jsonb NOT NULL DEFAULT '{}'::jsonb,
    result_version_refs jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((owner_id IS NULL) = (file_id IS NULL))
);
CREATE INDEX ai_jobs_object ON ai_jobs(object_id, content_generation, created_at DESC);
CREATE INDEX ai_jobs_pending ON ai_jobs(updated_at, id) WHERE status IN ('pending','running','planning');

CREATE TABLE ai_job_stages (
    job_id uuid NOT NULL REFERENCES ai_jobs(id),
    task_id uuid NOT NULL,
    target text NOT NULL,
    required boolean NOT NULL,
    outcome text NOT NULL DEFAULT '',
    output_id uuid,
    PRIMARY KEY (job_id, task_id)
);

CREATE TABLE ai_task_outbox (
    id uuid PRIMARY KEY,
    aggregate_id uuid NOT NULL,
    aggregate_version bigint,
    event_type text NOT NULL CHECK (event_type='task.plan.v1'),
    payload jsonb NOT NULL,
    trace_context jsonb NOT NULL DEFAULT '{}'::jsonb,
    event_xid xid8 NOT NULL DEFAULT pg_current_xact_id(),
    seq bigserial NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX ai_task_outbox_position ON ai_task_outbox(event_xid,seq);

CREATE TABLE ai_retire_receipts (
    event_id uuid PRIMARY KEY,
    input_digest text NOT NULL,
    disposition text NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    lifecycle_revision bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE VIEW ai_published_jobs AS
SELECT id,owner_id,file_id,object_id,content_generation,status,progress,error_code,error_message,
       requested_targets,capability_outcomes,result_version_refs
FROM ai_jobs WHERE owner_id IS NOT NULL;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_query') THEN
        GRANT SELECT ON ai_published_jobs TO yunpan_ai_query;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_commit') THEN
        GRANT SELECT,INSERT,UPDATE,DELETE ON ai_jobs,ai_job_stages,ai_task_outbox,ai_retire_receipts TO yunpan_ai_commit;
        GRANT USAGE,SELECT ON SEQUENCE ai_task_outbox_seq_seq TO yunpan_ai_commit;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_cache_source') THEN
        GRANT SELECT ON ai_task_outbox TO yunpan_ai_cache_source;
    END IF;
END;
$$;

COMMIT;
