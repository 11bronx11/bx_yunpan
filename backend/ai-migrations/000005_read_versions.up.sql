BEGIN;

CREATE FUNCTION ai_touch_read_version() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE obj uuid; rev bigint; observed timestamptz; current_epoch uuid; event_id uuid;
BEGIN
 IF TG_OP='UPDATE' AND to_jsonb(OLD)=to_jsonb(NEW) THEN RETURN NEW; END IF;
 IF TG_OP='DELETE' THEN obj=OLD.object_id; ELSE obj=NEW.object_id; END IF;
 INSERT INTO ai_read_versions(object_id,revision,last_xid) VALUES(obj,1,pg_current_xact_id())
 ON CONFLICT(object_id) DO UPDATE SET
 revision=CASE WHEN ai_read_versions.last_xid=pg_current_xact_id() THEN ai_read_versions.revision ELSE ai_read_versions.revision+1 END,
 last_xid=pg_current_xact_id(),updated_at=clock_timestamp() RETURNING revision INTO rev;
 observed=clock_timestamp(); SELECT epoch INTO STRICT current_epoch FROM cache_domains WHERE name='ai';event_id=gen_random_uuid();
 INSERT INTO ai_cache_projection_outbox(id,aggregate_id,event_type,payload)
 VALUES(event_id,obj,'cache.projection.requested.v1',jsonb_build_object(
   'operation_id',event_id,'source','ai','origin_epoch',current_epoch,'schema_version',1,
   'affected_scopes',jsonb_build_array(jsonb_build_object('type','ai','owner_id',obj,'resource_id',obj,
     'revision',rev::text,'state','readable','identity',obj::text,'observed_at',observed,'valid_until',observed+interval '60 seconds'))))
 ON CONFLICT(aggregate_id,event_xid) DO NOTHING;
 IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END $$;

CREATE TABLE cache_domains (
    name text NOT NULL,
    protocol_version integer NOT NULL DEFAULT 1,
    epoch uuid NOT NULL,
    conditional_enabled boolean NOT NULL DEFAULT false,
    configuration_revision bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT cache_domains_pkey PRIMARY KEY (name)
);

CREATE TABLE ai_read_versions (
    object_id uuid NOT NULL,
    revision bigint NOT NULL,
    last_xid xid8 NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ai_read_versions_revision_check CHECK ((revision > 0)),
    CONSTRAINT ai_read_versions_pkey PRIMARY KEY (object_id)
);

CREATE TABLE ai_cache_projection_outbox (
    id uuid NOT NULL,
    aggregate_id uuid NOT NULL,
    event_type text NOT NULL,
    aggregate_version bigint NOT NULL DEFAULT 1,
    payload jsonb NOT NULL,
    trace_context jsonb,
    event_xid xid8 NOT NULL DEFAULT pg_current_xact_id(),
    seq bigint GENERATED ALWAYS AS IDENTITY,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ai_cache_projection_outbox_aggregate_id_event_xid_key UNIQUE (aggregate_id, event_xid),
    CONSTRAINT ai_cache_projection_outbox_pkey PRIMARY KEY (id)
);
CREATE INDEX ai_cache_projection_outbox_position ON ai_cache_projection_outbox (event_xid, seq);

CREATE TABLE cache_projection_receipts (
    task_id uuid NOT NULL,
    semantic_key text NOT NULL,
    protocol_version integer NOT NULL,
    input_digest text NOT NULL,
    source text NOT NULL,
    outcome text NOT NULL,
    covered_scopes jsonb NOT NULL,
    completed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT cache_projection_receipts_source_check CHECK ((source = 'ai')),
    CONSTRAINT cache_projection_receipts_pkey PRIMARY KEY (task_id)
);

CREATE VIEW ai_published_cache_domain AS
 SELECT name,
    protocol_version,
    epoch,
    conditional_enabled,
    configuration_revision,
    updated_at
   FROM cache_domains
  WHERE (name = 'ai');

CREATE VIEW ai_published_read_versions AS
 SELECT object_id,
    revision,
    updated_at
   FROM ai_read_versions;

CREATE TRIGGER ai_capabilities_read_revision AFTER INSERT OR DELETE OR UPDATE ON ai_capability_status FOR EACH ROW EXECUTE FUNCTION ai_touch_read_version();

CREATE TRIGGER ai_content_read_revision AFTER DELETE OR UPDATE ON ai_content_versions FOR EACH ROW EXECUTE FUNCTION ai_touch_read_version();

CREATE TRIGGER ai_objects_read_revision AFTER INSERT OR DELETE OR UPDATE ON ai_objects FOR EACH ROW EXECUTE FUNCTION ai_touch_read_version();

CREATE TRIGGER ai_sources_read_revision AFTER DELETE OR UPDATE ON ai_sources FOR EACH ROW EXECUTE FUNCTION ai_touch_read_version();

CREATE TRIGGER ai_summaries_read_revision AFTER DELETE OR UPDATE ON ai_summaries FOR EACH ROW EXECUTE FUNCTION ai_touch_read_version();

CREATE TRIGGER ai_vectors_read_revision AFTER DELETE OR UPDATE ON ai_embedding_sets FOR EACH ROW EXECUTE FUNCTION ai_touch_read_version();

INSERT INTO cache_domains(name, epoch) VALUES ('ai', gen_random_uuid());

COMMIT;
