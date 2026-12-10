BEGIN;

ALTER TABLE outbox_events ADD COLUMN task_plan jsonb;

CREATE FUNCTION core_outbox_task_plan(event_id uuid, event_type text, aggregate_id uuid,
    payload jsonb, context jsonb, created_at timestamptz, accepted_at timestamptz)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
    input jsonb := context->'input';
    kind text;
    semantic_key text;
    owner_key text;
    resource_key text;
    shard_key text;
    due timestamptz;
    lifetime interval := COALESCE(NULLIF(current_setting('bx.task_lifetime',true), '')::interval, interval '24 hours');
BEGIN
    IF COALESCE((context->>'ignore')::boolean,false) THEN RETURN NULL; END IF;
    CASE event_type
    WHEN 'storage.operation_recover.v1', 'upload.operation_recover.v1' THEN
        kind := context->>'kind';
        IF kind IS NULL THEN RETURN NULL; END IF;
        semantic_key := kind||':'||(input->>'operation_id');
        resource_key := 'operation:'||(input->>'operation_id');
        IF input ? 'session_id' THEN
            owner_key := 'owner:'||(input->>'owner_id');
            resource_key := 'session:'||(input->>'session_id');
        END IF;
        IF input ? 'object_id' THEN resource_key := 'object:'||(input->>'object_id'); END IF;
        due := (context->>'available_at')::timestamptz;
        IF kind='multipart.sweep' THEN
            due := (context->>'created_at')::timestamptz +
                COALESCE(NULLIF(current_setting('bx.output_safety',true), '')::interval, interval '1 hour');
        END IF;
    WHEN 'object.verify_requested.v1' THEN
        IF input IS NULL THEN RETURN NULL; END IF;
        kind := 'upload.verify';
        semantic_key := kind||':'||aggregate_id||':v1';
        owner_key := 'owner:'||(input->>'owner_id');
        resource_key := 'session:'||aggregate_id;
    WHEN 'upload.expiry_requested.v1' THEN
        kind := 'upload.expire';
        semantic_key := kind||':'||(payload->>'upload_id');
        owner_key := 'owner:'||(payload->>'owner_id');
        resource_key := 'session:'||(payload->>'upload_id');
        input := jsonb_build_object('session_id',payload->>'upload_id','owner_id',payload->>'owner_id');
        due := (payload->>'expires_at')::timestamptz;
    WHEN 'object.ready.v1', 'media.thumbnail_requested.v1', 'object.gc_requested.v1' THEN
        IF input IS NULL THEN RETURN NULL; END IF;
        resource_key := 'object:'||aggregate_id;
        IF event_type='object.gc_requested.v1' THEN
            kind := 'object.authorize_delete';
            semantic_key := 'object.gc:'||aggregate_id||':'||(input->>'content_generation')||':'||(input->>'deletion_generation');
            due := COALESCE((context->>'gc_eligible_at')::timestamptz,created_at) +
                COALESCE(NULLIF(current_setting('bx.gc_delay',true), '')::interval, interval '24 hours');
        ELSE
            kind := 'thumbnail';
            semantic_key := kind||':'||aggregate_id||':'||(input->>'content_generation')||':v1';
        END IF;
    WHEN 'cache.projection.requested.v1' THEN
        kind := 'cache.version.publish';
        semantic_key := kind||':'||event_id;
        owner_key := 'cache:'||(payload->'affected_scopes'->0->>'owner_id');
        resource_key := semantic_key;
        shard_key := semantic_key;
        input := payload;
    ELSE RETURN NULL;
    END CASE;
    owner_key := COALESCE(owner_key,resource_key);
    shard_key := COALESCE(shard_key,owner_key);

    -- Match the existing Go input shape, including zero UUIDs and required
    -- bucket/key fields, so retries can reuse the registered task and receipt.
    IF kind <> 'cache.version.publish' THEN
        input := input - ARRAY(
            SELECT key FROM jsonb_each(input) WHERE key NOT IN ('bucket','key')
            AND value IN ('null'::jsonb,'""'::jsonb,'0'::jsonb,'[]'::jsonb)
        );
        input := jsonb_build_object(
            'operation_id','00000000-0000-0000-0000-000000000000',
            'session_id','00000000-0000-0000-0000-000000000000',
            'owner_id','00000000-0000-0000-0000-000000000000',
            'object_id','00000000-0000-0000-0000-000000000000',
            'event_id','00000000-0000-0000-0000-000000000000',
            'bucket','','key','') || input;
    END IF;
    RETURN jsonb_build_object('id',md5('bx/async/chain/v1:'||semantic_key)::uuid,
        'version',1,'deadline',GREATEST(accepted_at,due)+lifetime,
        'nodes',jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
            'key','work','kind',kind,'semantic_key',semantic_key,'input',input,
            'owner_key',owner_key,'resource_key',resource_key,'shard_key',shard_key,'not_before',due))));
END;
$$;

-- Preserve the existing source position and event digest for rows already
-- accepted into the control inbox. Unread rows now carry their frozen plan.
UPDATE outbox_events SET task_plan=core_outbox_task_plan(id,event_type,aggregate_id,payload,task_context,created_at,statement_timestamp())
WHERE event_type IN ('storage.operation_recover.v1','upload.operation_recover.v1',
    'object.verify_requested.v1','object.ready.v1','media.thumbnail_requested.v1','object.gc_requested.v1',
    'upload.expiry_requested.v1','cache.projection.requested.v1');

CREATE FUNCTION capture_core_outbox_task_plan() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.event_type='task.plan.v1' THEN
        NEW.task_plan := NEW.payload;
        RETURN NEW;
    END IF;
    NEW.task_plan := core_outbox_task_plan(NEW.id,NEW.event_type,NEW.aggregate_id,NEW.payload,
        core_outbox_task_context(NEW.event_type,NEW.aggregate_id,NEW.payload),NEW.created_at,clock_timestamp());
    IF NEW.task_plan IS NULL AND NEW.event_type IN ('upload.expiry_requested.v1','cache.projection.requested.v1') THEN
        RAISE EXCEPTION 'invalid task input for %', NEW.event_type;
    END IF;
    RETURN NEW;
END;
$$;

UPDATE outbox_events SET task_plan=payload WHERE event_type='task.plan.v1';

DROP TRIGGER capture_core_outbox_task_context ON outbox_events;
ALTER TABLE outbox_events DROP COLUMN task_context;
CREATE TRIGGER capture_core_outbox_task_plan
BEFORE INSERT ON outbox_events FOR EACH ROW
WHEN (NEW.event_type IN ('storage.operation_recover.v1','upload.operation_recover.v1',
    'object.verify_requested.v1','object.ready.v1','media.thumbnail_requested.v1','object.gc_requested.v1',
    'upload.expiry_requested.v1','cache.projection.requested.v1','task.plan.v1'))
EXECUTE FUNCTION capture_core_outbox_task_plan();

ALTER TABLE async_commit_receipts ADD COLUMN result_refs jsonb NOT NULL DEFAULT '{}'::jsonb;

INSERT INTO async_commit_receipts(semantic_key,input_digest,result_digest,result_id,outcome,created_at,task_id,effect_kind,result_refs)
SELECT semantic_key,input_digest,input_digest,task_id,outcome,completed_at,task_id,'cache.version.publish',
       jsonb_build_object('covered_scopes',covered_scopes)
FROM cache_projection_receipts;

DROP TABLE cache_projection_receipts;

CREATE VIEW core_cache_receipts AS
SELECT * FROM async_commit_receipts WHERE effect_kind='cache.version.publish'
WITH LOCAL CHECK OPTION;

COMMIT;
