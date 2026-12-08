BEGIN;

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE ai_objects (
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    content_hash text NOT NULL,
    size bigint NOT NULL,
    media_type text NOT NULL,
    lifecycle_revision bigint NOT NULL DEFAULT 0,
    tombstoned_at timestamptz,
    desired_source_seq bigint NOT NULL DEFAULT 0,
    desired_text_seq bigint NOT NULL DEFAULT 0,
    desired_vector_seq bigint NOT NULL DEFAULT 0,
    desired_summary_seq bigint NOT NULL DEFAULT 0,
    profile_id text NOT NULL,
    profile_revision text NOT NULL,
    active_source_id uuid,
    active_content_version_id uuid,
    active_embedding_set_id uuid,
    active_summary_id uuid,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ai_objects_content_generation_check CHECK ((content_generation > 0)),
    CONSTRAINT ai_objects_size_check CHECK ((size >= 0)),
    CONSTRAINT ai_objects_pkey PRIMARY KEY (object_id, content_generation)
);

CREATE TABLE ai_capability_status (
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    capability text NOT NULL,
    desired_seq bigint NOT NULL,
    latest_observed_seq bigint NOT NULL,
    latest_build_state text NOT NULL,
    error_code text NOT NULL DEFAULT '',
    safe_error_message text NOT NULL DEFAULT '',
    source_task_id uuid NOT NULL,
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ai_capability_status_capability_check CHECK ((capability = ANY (ARRAY['source', 'text', 'vector', 'summary']))),
    CONSTRAINT ai_capability_status_pkey PRIMARY KEY (object_id, content_generation, capability)
);

ALTER TABLE ONLY ai_capability_status
    ADD CONSTRAINT ai_capability_status_object_id_content_generation_fkey FOREIGN KEY (object_id, content_generation) REFERENCES ai_objects(object_id, content_generation);

CREATE VIEW ai_published_objects AS
 SELECT object_id,
    content_generation,
    content_hash,
    size,
    media_type,
    lifecycle_revision,
    tombstoned_at,
    desired_source_seq,
    desired_text_seq,
    desired_vector_seq,
    desired_summary_seq,
    profile_id,
    profile_revision,
    active_source_id,
    active_content_version_id,
    active_embedding_set_id,
    active_summary_id,
    created_at,
    updated_at
   FROM ai_objects
  WHERE (tombstoned_at IS NULL);

CREATE VIEW ai_published_capabilities AS
 SELECT s.object_id,
    s.content_generation,
    s.capability,
    s.desired_seq,
    s.latest_observed_seq,
    s.latest_build_state,
    s.error_code,
    s.safe_error_message,
    s.source_task_id,
    s.observed_at
   FROM (ai_capability_status s
     JOIN ai_published_objects o USING (object_id, content_generation));

COMMIT;
