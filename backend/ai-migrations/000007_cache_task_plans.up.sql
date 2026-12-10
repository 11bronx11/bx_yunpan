BEGIN;

CREATE FUNCTION ai_cache_task_plan(event_id uuid, evidence jsonb, deadline timestamptz)
RETURNS jsonb LANGUAGE sql STABLE AS $$
    SELECT jsonb_build_object('id',md5('bx/async/chain/v1:cache.ai.version.publish:'||event_id)::uuid,
        'version',1,'deadline',deadline,
        'nodes',jsonb_build_array(jsonb_build_object(
            'key','work','kind','cache.ai.version.publish','input',evidence,
            'semantic_key','cache.ai.version.publish:'||event_id,
            'owner_key','ai-cache:'||(evidence->'affected_scopes'->0->>'owner_id'),
            'resource_key','cache.ai.version.publish:'||event_id,'shard_key','cache.ai.version.publish:'||event_id)));
$$;

-- Re-append retained cache events at the new source's current xid. The
-- existing AI task cursor cannot skip these rows, and the node semantic key
-- matches any task already adopted from the old cache source.
INSERT INTO ai_task_outbox(id,aggregate_id,aggregate_version,event_type,payload,trace_context,created_at)
SELECT md5('ai-cache-task-event:'||id)::uuid,aggregate_id,aggregate_version,'task.plan.v1',
       ai_cache_task_plan(id,payload,statement_timestamp()+
           COALESCE(NULLIF(current_setting('bx.task_lifetime',true),'')::interval,interval '24 hours'))
       || jsonb_build_object('previous_cache_position',jsonb_build_object('xid',event_xid::text,'seq',seq)),
       COALESCE(trace_context,'{}'::jsonb),created_at
FROM ai_cache_projection_outbox
ORDER BY event_xid,seq;

CREATE OR REPLACE FUNCTION ai_touch_read_version() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE obj uuid; rev bigint; observed timestamptz; current_epoch uuid; event_id uuid; evidence jsonb;
BEGIN
    IF TG_OP='UPDATE' AND to_jsonb(OLD)=to_jsonb(NEW) THEN RETURN NEW; END IF;
    IF TG_OP='DELETE' THEN obj=OLD.object_id; ELSE obj=NEW.object_id; END IF;
    INSERT INTO ai_read_versions(object_id,revision,last_xid) VALUES(obj,1,pg_current_xact_id())
    ON CONFLICT(object_id) DO UPDATE SET revision=ai_read_versions.revision+1,
      last_xid=pg_current_xact_id(),updated_at=clock_timestamp()
    WHERE ai_read_versions.last_xid<>pg_current_xact_id() RETURNING revision INTO rev;
    IF FOUND THEN
        observed=clock_timestamp();
        SELECT epoch INTO STRICT current_epoch FROM cache_domains WHERE name='ai';
        event_id=gen_random_uuid();
        evidence := jsonb_build_object(
           'operation_id',event_id,'source','ai','origin_epoch',current_epoch,'schema_version',1,
           'affected_scopes',jsonb_build_array(jsonb_build_object(
               'type','ai','owner_id',obj,'resource_id',obj,'revision',rev::text,'state','readable',
               'identity',obj::text,'observed_at',observed,'valid_until',observed+interval '60 seconds')));
        INSERT INTO ai_task_outbox(id,aggregate_id,aggregate_version,event_type,payload)
        VALUES(event_id,obj,rev,'task.plan.v1',ai_cache_task_plan(event_id,evidence,observed+
            COALESCE(NULLIF(current_setting('bx.task_lifetime',true),'')::interval,interval '24 hours')));
    END IF;
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;

INSERT INTO ai_commit_receipts(result_id,task_id,generation,input_digest,result_digest,artifact_hash,effect_kind,
    outcome,published_refs,committed_at,contract_version)
SELECT task_id,task_id,0,input_digest,input_digest,'','cache.ai.version.publish',
       outcome,jsonb_build_object('covered_scopes',covered_scopes,'semantic_key',semantic_key),completed_at,1
FROM cache_projection_receipts;

CREATE UNIQUE INDEX ai_cache_receipt_task ON ai_commit_receipts(task_id)
WHERE effect_kind='cache.ai.version.publish';

DROP TABLE cache_projection_receipts, ai_cache_projection_outbox;

COMMIT;
