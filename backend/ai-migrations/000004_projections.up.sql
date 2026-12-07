BEGIN;

CREATE TABLE ai_projection_targets (
    id uuid NOT NULL,
    backend text NOT NULL,
    projection_kind text NOT NULL,
    target_version text NOT NULL,
    index_epoch bigint NOT NULL,
    config_digest text NOT NULL,
    state text NOT NULL,
    activated_at timestamptz,
    CONSTRAINT ai_projection_targets_backend_check CHECK ((backend = ANY (ARRAY['es', 'qd']))),
    CONSTRAINT ai_projection_targets_check CHECK ((((backend = 'es') AND (projection_kind = 'text')) OR ((backend = 'qd') AND (projection_kind = 'vector')))),
    CONSTRAINT ai_projection_targets_state_check CHECK ((state = ANY (ARRAY['building', 'active', 'retired', 'failed']))),
    CONSTRAINT ai_projection_targets_pkey PRIMARY KEY (id)
);
CREATE UNIQUE INDEX ai_projection_targets_active ON ai_projection_targets (backend, projection_kind) WHERE (state = 'active');

CREATE TABLE ai_projection_states (
    backend text NOT NULL,
    target_id uuid NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    content_version_id uuid NOT NULL,
    embedding_set_id uuid,
    artifact_version_id uuid NOT NULL,
    operation text NOT NULL,
    source_revision bigint NOT NULL,
    artifact_hash text NOT NULL,
    expected_count integer NOT NULL,
    applied_count integer NOT NULL,
    state text NOT NULL,
    last_error text NOT NULL DEFAULT '',
    published_at timestamptz,
    CONSTRAINT ai_projection_states_check CHECK ((((backend = 'es') AND (embedding_set_id IS NULL) AND (artifact_version_id = content_version_id)) OR ((backend = 'qd') AND (embedding_set_id IS NOT NULL) AND (artifact_version_id = embedding_set_id)))),
    CONSTRAINT ai_projection_states_check1 CHECK (((state <> 'complete') OR (expected_count = applied_count))),
    CONSTRAINT ai_projection_states_operation_check CHECK ((operation = ANY (ARRAY['upsert', 'delete']))),
    CONSTRAINT ai_projection_states_pkey PRIMARY KEY (target_id, artifact_version_id, operation)
);

CREATE TABLE ai_orphan_projections (
    backend text NOT NULL,
    target_id uuid NOT NULL,
    target_version text NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    artifact_version_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    task_id uuid,
    input_digest text NOT NULL DEFAULT '',
    writer_deadline timestamptz,
    CONSTRAINT ai_orphan_projections_backend_check CHECK ((backend = ANY (ARRAY['es', 'qd']))),
    CONSTRAINT ai_orphan_projections_pkey PRIMARY KEY (backend, target_id, artifact_version_id)
);

ALTER TABLE ONLY ai_projection_states
    ADD CONSTRAINT ai_projection_states_object_id_content_generation_fkey FOREIGN KEY (object_id, content_generation) REFERENCES ai_objects(object_id, content_generation);

ALTER TABLE ONLY ai_projection_states
    ADD CONSTRAINT ai_projection_states_target_id_fkey FOREIGN KEY (target_id) REFERENCES ai_projection_targets(id);

CREATE VIEW ai_projection_catalog AS
 SELECT id,
    backend,
    projection_kind,
    target_version,
    index_epoch,
    config_digest,
    state,
    activated_at
   FROM ai_projection_targets;

CREATE VIEW ai_published_orphan_projections AS
 SELECT backend,
    target_id,
    target_version,
    object_id,
    content_generation,
    artifact_version_id,
    created_at
   FROM ai_orphan_projections;

CREATE VIEW ai_published_projections AS
 SELECT backend,
    target_id,
    object_id,
    content_generation,
    content_version_id,
    embedding_set_id,
    artifact_version_id,
    operation,
    source_revision,
    artifact_hash,
    expected_count,
    applied_count,
    state,
    last_error,
    published_at
   FROM ai_projection_states
  WHERE (state = 'complete');

CREATE VIEW ai_published_targets AS
 SELECT id,
    backend,
    projection_kind,
    target_version,
    index_epoch,
    config_digest,
    state,
    activated_at
   FROM ai_projection_targets
  WHERE (state = 'active');

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_orphan_projections FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_projection_states FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

COMMIT;
