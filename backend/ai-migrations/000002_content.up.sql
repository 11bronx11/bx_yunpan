BEGIN;

CREATE FUNCTION ai_search_terms(value text, for_query boolean DEFAULT false) RETURNS text
    LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE
    AS $$
DECLARE
    part text[];
    chars text[];
    word text;
    key text;
    terms text[] := '{}';
    n integer;
    i integer;
BEGIN
    FOR part IN SELECT regexp_matches(lower(normalize(value, NFKC)),
        '([〇㐀-䶿一-鿿豈-﫿𠀀-𲎯]+)|([^〇㐀-䶿一-鿿豈-﫿𠀀-𲎯]+)', 'g')
    LOOP
        IF part[1] IS NULL THEN
            FOR word IN SELECT matches[1] FROM regexp_matches(part[2], '([[:alnum:]]+)', 'g') AS words(matches) LOOP
                IF octet_length(word) > 96 THEN
                    key := 'x' || encode(sha256(convert_to('w' || word, 'UTF8')), 'hex');
                ELSE
                    key := 'w' || encode(convert_to(word, 'UTF8'), 'hex');
                END IF;
                terms := array_append(terms, key);
            END LOOP;
        ELSE
            chars := regexp_split_to_array(part[1], '');
            n := array_length(chars, 1);
            FOR i IN 1..n LOOP
                IF NOT for_query OR n = 1 THEN
                    terms := array_append(terms, 'h' || encode(convert_to(chars[i], 'UTF8'), 'hex'));
                END IF;
                IF i < n THEN
                    terms := array_append(terms, 'h' || encode(convert_to(chars[i] || chars[i + 1], 'UTF8'), 'hex'));
                END IF;
            END LOOP;
        END IF;
    END LOOP;
    RETURN array_to_string(terms, ' ');
END;
$$;

CREATE FUNCTION ai_fts_text(value text) RETURNS tsvector
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
 SELECT to_tsvector('pg_catalog.simple', ai_search_terms(COALESCE(value,''),false))
$$;

CREATE FUNCTION ai_fts_query(value text) RETURNS tsquery
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
 SELECT plainto_tsquery('pg_catalog.simple', ai_search_terms(COALESCE(value,''),true))
$$;

CREATE FUNCTION ai_child_fts_update() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 NEW.content_tsv=ai_fts_text(CASE WHEN btrim(NEW.heading_path)='' OR NEW.content=btrim(NEW.heading_path) OR
  left(NEW.content,length(btrim(NEW.heading_path))+1)=btrim(NEW.heading_path)||E'\n'
  THEN NEW.content ELSE btrim(NEW.heading_path)||E'\n\n'||NEW.content END);
 RETURN NEW;
END $$;

CREATE TABLE ai_sources (
    id uuid NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    source_seq bigint NOT NULL,
    input_digest text NOT NULL,
    profile_revision text NOT NULL,
    parser_id text NOT NULL,
    parser_version text NOT NULL,
    parser_profile_version text NOT NULL,
    vision_model_version text NOT NULL DEFAULT '',
    language text NOT NULL DEFAULT '',
    quality jsonb NOT NULL DEFAULT '{}'::jsonb,
    warnings jsonb NOT NULL DEFAULT '[]'::jsonb,
    block_count integer NOT NULL,
    source_hash text NOT NULL,
    publication_state text NOT NULL DEFAULT 'published',
    prepared_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retired_at timestamptz,
    coverage text NOT NULL DEFAULT 'complete',
    CONSTRAINT ai_sources_block_count_check CHECK ((block_count >= 0)),
    CONSTRAINT ai_sources_coverage_check CHECK ((coverage = ANY (ARRAY['complete', 'partial', 'none']))),
    CONSTRAINT ai_sources_publication_state_check CHECK ((publication_state = ANY (ARRAY['published', 'retired']))),
    CONSTRAINT ai_sources_object_id_content_generation_id_key UNIQUE (object_id, content_generation, id),
    CONSTRAINT ai_sources_object_id_content_generation_source_seq_profile__key UNIQUE (object_id, content_generation, source_seq, profile_revision),
    CONSTRAINT ai_sources_pkey PRIMARY KEY (id)
);

CREATE TABLE ai_source_blocks (
    source_id uuid NOT NULL,
    ordinal integer NOT NULL,
    block_key text NOT NULL,
    text text NOT NULL,
    kind text NOT NULL,
    heading_path text NOT NULL DEFAULT '',
    location jsonb NOT NULL DEFAULT '{}'::jsonb,
    source_start bigint,
    source_end bigint,
    offset_unit text NOT NULL DEFAULT 'unknown',
    location_precision text NOT NULL DEFAULT 'block',
    source_kind text NOT NULL DEFAULT 'document',
    encoding text NOT NULL DEFAULT '',
    merged_ranges jsonb NOT NULL DEFAULT '[]'::jsonb,
    CONSTRAINT ai_source_blocks_ordinal_check CHECK ((ordinal >= 0)),
    CONSTRAINT ai_source_blocks_pkey PRIMARY KEY (source_id, ordinal),
    CONSTRAINT ai_source_blocks_source_id_block_key_key UNIQUE (source_id, block_key)
);

CREATE TABLE ai_content_versions (
    id uuid NOT NULL,
    source_id uuid NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    text_seq bigint NOT NULL,
    chunker_version text NOT NULL,
    tokenizer_id text NOT NULL,
    tokenizer_version text NOT NULL,
    config_digest text NOT NULL,
    parent_count integer NOT NULL,
    child_count integer NOT NULL,
    text_hash text NOT NULL,
    coverage text NOT NULL,
    truncated boolean NOT NULL DEFAULT false,
    warnings jsonb NOT NULL DEFAULT '[]'::jsonb,
    publication_state text NOT NULL DEFAULT 'published',
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retired_at timestamptz,
    CONSTRAINT ai_content_versions_child_count_check CHECK ((child_count >= 0)),
    CONSTRAINT ai_content_versions_coverage_check CHECK ((coverage = ANY (ARRAY['complete', 'partial', 'none']))),
    CONSTRAINT ai_content_versions_parent_count_check CHECK ((parent_count >= 0)),
    CONSTRAINT ai_content_versions_publication_state_check CHECK ((publication_state = ANY (ARRAY['published', 'retired']))),
    CONSTRAINT ai_content_versions_object_id_content_generation_id_key UNIQUE (object_id, content_generation, id),
    CONSTRAINT ai_content_versions_pkey PRIMARY KEY (id),
    CONSTRAINT ai_content_versions_source_id_text_seq_config_digest_key UNIQUE (source_id, text_seq, config_digest)
);

CREATE TABLE ai_parent_chunks (
    id uuid NOT NULL,
    content_version_id uuid NOT NULL,
    ordinal integer NOT NULL,
    parent_key text NOT NULL,
    content text NOT NULL,
    heading_path text NOT NULL DEFAULT '',
    kind text NOT NULL,
    block_start integer NOT NULL,
    block_end integer NOT NULL,
    location jsonb NOT NULL DEFAULT '{}'::jsonb,
    token_count integer NOT NULL,
    token_count_is_estimate boolean NOT NULL DEFAULT true,
    CONSTRAINT ai_parent_chunks_token_count_check CHECK ((token_count > 0)),
    CONSTRAINT ai_parent_chunks_content_version_id_id_key UNIQUE (content_version_id, id),
    CONSTRAINT ai_parent_chunks_content_version_id_ordinal_key UNIQUE (content_version_id, ordinal),
    CONSTRAINT ai_parent_chunks_pkey PRIMARY KEY (id)
);

CREATE TABLE ai_child_chunks (
    id uuid NOT NULL,
    content_version_id uuid NOT NULL,
    parent_id uuid NOT NULL,
    ordinal integer NOT NULL,
    child_key text NOT NULL,
    content text NOT NULL,
    heading_path text NOT NULL DEFAULT '',
    location jsonb NOT NULL DEFAULT '{}'::jsonb,
    block_start integer NOT NULL,
    block_end integer NOT NULL,
    parent_start integer NOT NULL,
    parent_end integer NOT NULL,
    location_precision text NOT NULL DEFAULT 'block',
    token_count integer NOT NULL,
    token_count_is_estimate boolean NOT NULL DEFAULT true,
    content_tsv tsvector NOT NULL DEFAULT ''::tsvector,
    CONSTRAINT ai_child_chunks_check CHECK ((parent_end > parent_start)),
    CONSTRAINT ai_child_chunks_parent_start_check CHECK ((parent_start >= 0)),
    CONSTRAINT ai_child_chunks_token_count_check CHECK ((token_count > 0)),
    CONSTRAINT ai_child_chunks_content_version_id_id_key UNIQUE (content_version_id, id),
    CONSTRAINT ai_child_chunks_content_version_id_ordinal_key UNIQUE (content_version_id, ordinal),
    CONSTRAINT ai_child_chunks_pkey PRIMARY KEY (id)
);
CREATE INDEX ai_child_fts ON ai_child_chunks USING gin (content_tsv);
CREATE INDEX ai_child_parent ON ai_child_chunks (content_version_id, parent_id);

CREATE TABLE ai_embedding_sets (
    id uuid NOT NULL,
    content_version_id uuid NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    vector_seq bigint NOT NULL,
    provider text NOT NULL,
    model text NOT NULL,
    revision text NOT NULL,
    dimension integer NOT NULL,
    distance_metric text NOT NULL DEFAULT 'cosine',
    normalization text NOT NULL,
    input_digest text NOT NULL,
    vector_count integer NOT NULL,
    publication_state text NOT NULL DEFAULT 'published',
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retired_at timestamptz,
    CONSTRAINT ai_embedding_sets_dimension_check CHECK ((dimension = 1024)),
    CONSTRAINT ai_embedding_sets_vector_count_check CHECK ((vector_count > 0)),
    CONSTRAINT ai_embedding_sets_content_version_id_id_key UNIQUE (content_version_id, id),
    CONSTRAINT ai_embedding_sets_content_version_id_vector_seq_input_diges_key UNIQUE (content_version_id, vector_seq, input_digest),
    CONSTRAINT ai_embedding_sets_object_id_content_generation_content_vers_key UNIQUE (object_id, content_generation, content_version_id, id),
    CONSTRAINT ai_embedding_sets_pkey PRIMARY KEY (id)
);

CREATE TABLE ai_chunk_vectors (
    embedding_set_id uuid NOT NULL,
    child_id uuid NOT NULL,
    content_version_id uuid NOT NULL,
    embedding vector(1024) NOT NULL,
    input_text_hash text NOT NULL,
    CONSTRAINT ai_chunk_vectors_pkey PRIMARY KEY (embedding_set_id, child_id)
);
CREATE INDEX ai_vectors_cosine ON ai_chunk_vectors USING hnsw (embedding vector_cosine_ops);

CREATE TABLE ai_summaries (
    id uuid NOT NULL,
    source_id uuid NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    summary_seq bigint NOT NULL,
    provider text NOT NULL,
    chat_model text NOT NULL,
    revision text NOT NULL,
    prompt_version text NOT NULL,
    strategy_version text NOT NULL,
    input_digest text NOT NULL,
    summary text NOT NULL,
    tags jsonb NOT NULL DEFAULT '[]'::jsonb,
    language text NOT NULL,
    coverage text NOT NULL,
    source_block_count integer NOT NULL,
    processed_block_count integer NOT NULL,
    truncated boolean NOT NULL DEFAULT false,
    warnings jsonb NOT NULL DEFAULT '[]'::jsonb,
    publication_state text NOT NULL DEFAULT 'published',
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retired_at timestamptz,
    CONSTRAINT ai_summaries_check CHECK (((processed_block_count >= 0) AND (processed_block_count <= source_block_count))),
    CONSTRAINT ai_summaries_check1 CHECK (((coverage <> 'complete') OR ((processed_block_count = source_block_count) AND (NOT truncated)))),
    CONSTRAINT ai_summaries_coverage_check CHECK ((coverage = ANY (ARRAY['complete', 'partial', 'none']))),
    CONSTRAINT ai_summaries_object_id_content_generation_id_key UNIQUE (object_id, content_generation, id),
    CONSTRAINT ai_summaries_pkey PRIMARY KEY (id),
    CONSTRAINT ai_summaries_source_id_summary_seq_input_digest_key UNIQUE (source_id, summary_seq, input_digest)
);

ALTER TABLE ONLY ai_child_chunks
    ADD CONSTRAINT ai_child_chunks_content_version_id_fkey FOREIGN KEY (content_version_id) REFERENCES ai_content_versions(id);

ALTER TABLE ONLY ai_child_chunks
    ADD CONSTRAINT ai_child_chunks_content_version_id_parent_id_fkey FOREIGN KEY (content_version_id, parent_id) REFERENCES ai_parent_chunks(content_version_id, id);

ALTER TABLE ONLY ai_chunk_vectors
    ADD CONSTRAINT ai_chunk_vectors_content_version_id_child_id_fkey FOREIGN KEY (content_version_id, child_id) REFERENCES ai_child_chunks(content_version_id, id);

ALTER TABLE ONLY ai_chunk_vectors
    ADD CONSTRAINT ai_chunk_vectors_content_version_id_embedding_set_id_fkey FOREIGN KEY (content_version_id, embedding_set_id) REFERENCES ai_embedding_sets(content_version_id, id);

ALTER TABLE ONLY ai_content_versions
    ADD CONSTRAINT ai_content_versions_object_id_content_generation_source_id_fkey FOREIGN KEY (object_id, content_generation, source_id) REFERENCES ai_sources(object_id, content_generation, id);

ALTER TABLE ONLY ai_embedding_sets
    ADD CONSTRAINT ai_embedding_sets_object_id_content_generation_content_ver_fkey FOREIGN KEY (object_id, content_generation, content_version_id) REFERENCES ai_content_versions(object_id, content_generation, id);

ALTER TABLE ONLY ai_parent_chunks
    ADD CONSTRAINT ai_parent_chunks_content_version_id_fkey FOREIGN KEY (content_version_id) REFERENCES ai_content_versions(id);

ALTER TABLE ONLY ai_source_blocks
    ADD CONSTRAINT ai_source_blocks_source_id_fkey FOREIGN KEY (source_id) REFERENCES ai_sources(id);

ALTER TABLE ONLY ai_sources
    ADD CONSTRAINT ai_sources_object_id_content_generation_fkey FOREIGN KEY (object_id, content_generation) REFERENCES ai_objects(object_id, content_generation);

ALTER TABLE ONLY ai_summaries
    ADD CONSTRAINT ai_summaries_object_id_content_generation_source_id_fkey FOREIGN KEY (object_id, content_generation, source_id) REFERENCES ai_sources(object_id, content_generation, id);

ALTER TABLE ONLY ai_objects
    ADD CONSTRAINT ai_active_content FOREIGN KEY (object_id, content_generation, active_content_version_id) REFERENCES ai_content_versions(object_id, content_generation, id);

ALTER TABLE ONLY ai_objects
    ADD CONSTRAINT ai_active_source FOREIGN KEY (object_id, content_generation, active_source_id) REFERENCES ai_sources(object_id, content_generation, id);

ALTER TABLE ONLY ai_objects
    ADD CONSTRAINT ai_active_summary FOREIGN KEY (object_id, content_generation, active_summary_id) REFERENCES ai_summaries(object_id, content_generation, id);

ALTER TABLE ONLY ai_objects
    ADD CONSTRAINT ai_active_vectors FOREIGN KEY (object_id, content_generation, active_content_version_id, active_embedding_set_id) REFERENCES ai_embedding_sets(object_id, content_generation, content_version_id, id);

CREATE VIEW ai_published_sources AS
 SELECT s.id,
    s.object_id,
    s.content_generation,
    s.source_seq,
    s.input_digest,
    s.profile_revision,
    s.parser_id,
    s.parser_version,
    s.parser_profile_version,
    s.vision_model_version,
    s.language,
    s.quality,
    s.warnings,
    s.block_count,
    s.source_hash,
    s.publication_state,
    s.prepared_at,
    s.published_at,
    s.retired_at,
    s.coverage
   FROM (ai_sources s
     JOIN ai_objects o USING (object_id, content_generation))
  WHERE ((o.tombstoned_at IS NULL) AND (s.publication_state = 'published'));

CREATE VIEW ai_published_blocks AS
 SELECT b.source_id,
    b.ordinal,
    b.block_key,
    b.text,
    b.kind,
    b.heading_path,
    b.location,
    b.source_start,
    b.source_end,
    b.offset_unit,
    b.location_precision,
    b.source_kind,
    b.encoding,
    b.merged_ranges
   FROM (ai_source_blocks b
     JOIN ai_published_sources s ON ((s.id = b.source_id)));

CREATE VIEW ai_published_content AS
 SELECT c.id,
    c.source_id,
    c.object_id,
    c.content_generation,
    c.text_seq,
    c.chunker_version,
    c.tokenizer_id,
    c.tokenizer_version,
    c.config_digest,
    c.parent_count,
    c.child_count,
    c.text_hash,
    c.coverage,
    c.truncated,
    c.warnings,
    c.publication_state,
    c.published_at,
    c.retired_at
   FROM (ai_content_versions c
     JOIN ai_objects o USING (object_id, content_generation))
  WHERE ((o.tombstoned_at IS NULL) AND (c.publication_state = 'published'));

CREATE VIEW ai_published_children AS
 SELECT p.id,
    p.content_version_id,
    p.parent_id,
    p.ordinal,
    p.child_key,
    p.content,
    p.heading_path,
    p.location,
    p.block_start,
    p.block_end,
    p.parent_start,
    p.parent_end,
    p.location_precision,
    p.token_count,
    p.token_count_is_estimate,
    p.content_tsv
   FROM (ai_child_chunks p
     JOIN ai_published_content c ON ((c.id = p.content_version_id)));

CREATE VIEW ai_published_parents AS
 SELECT p.id,
    p.content_version_id,
    p.ordinal,
    p.parent_key,
    p.content,
    p.heading_path,
    p.kind,
    p.block_start,
    p.block_end,
    p.location,
    p.token_count,
    p.token_count_is_estimate
   FROM (ai_parent_chunks p
     JOIN ai_published_content c ON ((c.id = p.content_version_id)));

CREATE VIEW ai_published_sets AS
 SELECT s.id,
    s.content_version_id,
    s.object_id,
    s.content_generation,
    s.vector_seq,
    s.provider,
    s.model,
    s.revision,
    s.dimension,
    s.distance_metric,
    s.normalization,
    s.input_digest,
    s.vector_count,
    s.publication_state,
    s.published_at,
    s.retired_at
   FROM (ai_embedding_sets s
     JOIN ai_objects o USING (object_id, content_generation))
  WHERE ((o.tombstoned_at IS NULL) AND (s.publication_state = 'published'));

CREATE VIEW ai_published_summaries AS
 SELECT s.id,
    s.source_id,
    s.object_id,
    s.content_generation,
    s.summary_seq,
    s.provider,
    s.chat_model,
    s.revision,
    s.prompt_version,
    s.strategy_version,
    s.input_digest,
    s.summary,
    s.tags,
    s.language,
    s.coverage,
    s.source_block_count,
    s.processed_block_count,
    s.truncated,
    s.warnings,
    s.publication_state,
    s.published_at,
    s.retired_at
   FROM (ai_summaries s
     JOIN ai_objects o USING (object_id, content_generation))
  WHERE ((o.tombstoned_at IS NULL) AND (s.publication_state = 'published'));

CREATE VIEW ai_published_vectors AS
 SELECT embedding_set_id,
    child_id,
    content_version_id,
    embedding,
    input_text_hash
   FROM ai_chunk_vectors v
  WHERE (EXISTS ( SELECT 1
           FROM ai_published_sets s
          WHERE (s.id = v.embedding_set_id)
         OFFSET 0));

CREATE TRIGGER ai_child_fts BEFORE INSERT OR UPDATE OF content, heading_path ON ai_child_chunks FOR EACH ROW EXECUTE FUNCTION ai_child_fts_update();

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_content_versions FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_embedding_sets FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_sources FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

CREATE TRIGGER ai_content_writer BEFORE INSERT OR UPDATE ON ai_summaries FOR EACH ROW EXECUTE FUNCTION fence_ai_content_writer();

COMMIT;
