BEGIN;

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

CREATE OR REPLACE FUNCTION ai_touch_read_version() RETURNS trigger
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

INSERT INTO ai_cache_projection_outbox(id,aggregate_id,event_type,aggregate_version,payload,trace_context,event_xid,seq,created_at)
OVERRIDING SYSTEM VALUE
SELECT (payload->'nodes'->0->'input'->>'operation_id')::uuid,aggregate_id,'cache.projection.requested.v1',
       COALESCE(aggregate_version,1),payload->'nodes'->0->'input',trace_context,
       (payload->'previous_cache_position'->>'xid')::xid8,(payload->'previous_cache_position'->>'seq')::bigint,created_at
FROM ai_task_outbox WHERE payload ? 'previous_cache_position'
AND payload->'nodes'->0->>'kind'='cache.ai.version.publish';

SELECT setval(pg_get_serial_sequence('ai_cache_projection_outbox','seq'),COALESCE(max(seq),1),max(seq) IS NOT NULL)
FROM ai_cache_projection_outbox;

INSERT INTO ai_cache_projection_outbox(id,aggregate_id,event_type,aggregate_version,payload,trace_context,event_xid,created_at)
SELECT (payload->'nodes'->0->'input'->>'operation_id')::uuid,aggregate_id,'cache.projection.requested.v1',
       COALESCE(aggregate_version,1),payload->'nodes'->0->'input',trace_context,event_xid,created_at
FROM ai_task_outbox WHERE NOT (payload ? 'previous_cache_position')
AND payload->'nodes'->0->>'kind'='cache.ai.version.publish'
ORDER BY event_xid,seq;
DELETE FROM ai_task_outbox WHERE payload->'nodes'->0->>'kind'='cache.ai.version.publish';

INSERT INTO cache_projection_receipts(task_id,semantic_key,protocol_version,input_digest,source,outcome,covered_scopes,completed_at)
SELECT task_id,published_refs->>'semantic_key',3,input_digest,'ai',outcome,published_refs->'covered_scopes',committed_at
FROM ai_commit_receipts WHERE effect_kind='cache.ai.version.publish';

DROP INDEX ai_cache_receipt_task;
DELETE FROM ai_commit_receipts WHERE effect_kind='cache.ai.version.publish';
DROP FUNCTION ai_cache_task_plan(uuid,jsonb,timestamptz);
COMMIT;
