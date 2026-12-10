BEGIN;

DO $$
DECLARE active_schema text := current_schema(); archive_schema text := active_schema||'_legacy_jobs';
BEGIN
    IF to_regnamespace(archive_schema) IS NOT NULL THEN
        EXECUTE format('ALTER TABLE %I.async_tasks SET SCHEMA %I',archive_schema,active_schema);
        EXECUTE format('ALTER TABLE %I.ai_resource_intents SET SCHEMA %I',archive_schema,active_schema);
        EXECUTE format('ALTER TABLE %I.ai_job_requests SET SCHEMA %I',archive_schema,active_schema);
        EXECUTE format('DROP SCHEMA %I',archive_schema);
        ALTER TABLE async_tasks ADD CONSTRAINT async_tasks_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;
        ALTER TABLE ai_resource_intents ADD CONSTRAINT ai_resource_intents_object_id_fkey FOREIGN KEY (object_id) REFERENCES file_objects(id) NOT VALID;
    ELSE
        CREATE TABLE async_tasks (
            id uuid NOT NULL,
            owner_id uuid,
            task_type varchar(128) NOT NULL,
            dedupe_key varchar(255) NOT NULL,
            resource_type varchar(64),
            resource_id uuid,
            status varchar(32) NOT NULL,
            progress integer NOT NULL DEFAULT 0,
            attempt integer NOT NULL DEFAULT 0,
            error_code varchar(128),
            error_message text,
            created_at timestamptz NOT NULL DEFAULT now(),
            updated_at timestamptz NOT NULL DEFAULT now(),
            version bigint NOT NULL DEFAULT 1,
            CONSTRAINT async_tasks_progress_check CHECK (((progress >= 0) AND (progress <= 100))),
            CONSTRAINT async_tasks_version_check CHECK (version > 0),
            CONSTRAINT async_tasks_pkey PRIMARY KEY (id),
            CONSTRAINT async_tasks_task_type_dedupe_key_key UNIQUE (task_type, dedupe_key),
            CONSTRAINT async_tasks_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE
        );
        CREATE INDEX idx_async_tasks_recovery ON async_tasks (status, updated_at, task_type);

        CREATE TABLE ai_resource_intents (
            object_id uuid NOT NULL,
            content_generation bigint NOT NULL,
            source_seq bigint NOT NULL DEFAULT 1,
            text_seq bigint NOT NULL DEFAULT 1,
            vector_seq bigint NOT NULL DEFAULT 1,
            summary_seq bigint NOT NULL DEFAULT 1,
            profile_id text NOT NULL DEFAULT 'default',
            profile_revision text NOT NULL DEFAULT 'v1',
            last_request_id uuid NOT NULL,
            created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
            updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
            CONSTRAINT ai_resource_intents_content_generation_check CHECK (content_generation > 0),
            CONSTRAINT ai_resource_intents_source_seq_check CHECK (source_seq >= 0),
            CONSTRAINT ai_resource_intents_summary_seq_check CHECK (summary_seq >= 0),
            CONSTRAINT ai_resource_intents_text_seq_check CHECK (text_seq >= 0),
            CONSTRAINT ai_resource_intents_vector_seq_check CHECK (vector_seq >= 0),
            CONSTRAINT ai_resource_intents_pkey PRIMARY KEY (object_id, content_generation),
            CONSTRAINT ai_resource_intents_object_id_fkey FOREIGN KEY (object_id) REFERENCES file_objects(id)
        );

        CREATE TABLE ai_job_requests (
            job_id uuid NOT NULL,
            owner_id uuid NOT NULL,
            file_id uuid NOT NULL,
            object_id uuid NOT NULL,
            content_generation bigint NOT NULL,
            requested_targets jsonb NOT NULL,
            profile_revisions jsonb NOT NULL,
            requested_seqs jsonb NOT NULL,
            request_digest text NOT NULL,
            capability_outcomes jsonb NOT NULL DEFAULT '{}'::jsonb,
            result_version_refs jsonb NOT NULL DEFAULT '{}'::jsonb,
            created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
            finished_at timestamptz,
            CONSTRAINT ai_job_requests_pkey PRIMARY KEY (job_id),
            CONSTRAINT ai_job_requests_job_id_fkey FOREIGN KEY (job_id) REFERENCES async_tasks(id)
        );
        CREATE INDEX ai_job_requests_object ON ai_job_requests (object_id, content_generation);

    END IF;
END;
$$;

COMMIT;
