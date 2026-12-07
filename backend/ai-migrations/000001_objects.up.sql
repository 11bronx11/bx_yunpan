BEGIN;

CREATE EXTENSION IF NOT EXISTS vector;

CREATE FUNCTION fence_ai_publication_writer() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF current_setting('bx.ai_protocol', true) IS DISTINCT FROM 'v3' THEN
  RAISE EXCEPTION 'AI objects require a v3 writer';
 END IF;
 RETURN NEW;
END $$;

CREATE FUNCTION fence_ai_content_writer() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE row_data jsonb := to_jsonb(NEW); direct boolean;
BEGIN
 SELECT writer_protocol=3 INTO direct FROM ai_objects
 WHERE object_id=(row_data->>'object_id')::uuid AND content_generation=(row_data->>'content_generation')::bigint;
 IF direct AND current_setting('bx.ai_protocol',true) IS DISTINCT FROM 'v3' THEN
  RAISE EXCEPTION 'AI content requires direct protocol writer';
 END IF;
 RETURN NEW;
END $$;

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
    writer_protocol integer NOT NULL DEFAULT 3,
    CONSTRAINT ai_objects_content_generation_check CHECK ((content_generation > 0)),
    CONSTRAINT ai_objects_size_check CHECK ((size >= 0)),
    CONSTRAINT ai_objects_writer_protocol_check CHECK (writer_protocol = 3),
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

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_capability_status FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

CREATE TRIGGER ai_object_writer BEFORE INSERT OR UPDATE ON ai_objects FOR EACH ROW EXECUTE FUNCTION fence_ai_publication_writer();

COMMIT;
