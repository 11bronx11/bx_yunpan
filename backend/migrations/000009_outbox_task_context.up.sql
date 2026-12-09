BEGIN;

ALTER TABLE outbox_events ADD COLUMN task_context jsonb;

CREATE TABLE upload_expiry_scan (
    singleton boolean PRIMARY KEY CHECK (singleton),
    cursor_time timestamptz NOT NULL DEFAULT 'epoch',
    cursor_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000'
);
INSERT INTO upload_expiry_scan(singleton) VALUES (true);

-- Resolve Core routing and immutable execution inputs at the source. The
-- original event payload and position stay intact when enriching old rows.
CREATE FUNCTION core_outbox_task_context(event_type text, aggregate_id uuid, payload jsonb)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
    op storage_operations%ROWTYPE;
    session upload_sessions%ROWTYPE;
    obj file_objects%ROWTYPE;
    input jsonb := '{}'::jsonb;
    context jsonb := '{}'::jsonb;
BEGIN
    CASE event_type
    WHEN 'storage.operation_recover.v1', 'upload.operation_recover.v1' THEN
        IF NOT COALESCE(pg_input_is_valid(payload->>'operation_id','uuid'),false) THEN RETURN NULL; END IF;
        SELECT * INTO op FROM storage_operations WHERE id = (payload->>'operation_id')::uuid;
        IF NOT FOUND THEN RETURN NULL; END IF;
        context := jsonb_build_object('kind',op.operation_type,'available_at',op.available_at,'created_at',op.created_at);
        input := jsonb_build_object('operation_id',op.id);
        IF op.operation_type <> 'multipart.complete' THEN
            input := input || jsonb_build_object(
                'bucket',COALESCE(op.source_bucket,''),'key',COALESCE(op.source_key,''),
                'target_bucket',COALESCE(op.target_bucket,''),'target_key',COALESCE(op.target_key,''),
                'upload_id',CASE WHEN op.operation_type='multipart.create' THEN '' ELSE COALESCE(op.storage_upload_id,'') END);
        END IF;
        IF op.upload_session_id IS NOT NULL THEN
            SELECT * INTO session FROM upload_sessions WHERE id=op.upload_session_id;
            IF NOT FOUND THEN RETURN NULL; END IF;
            input := input || jsonb_build_object('session_id',session.id,'owner_id',session.user_id);
            IF op.operation_type <> 'multipart.complete' THEN
                input := input || jsonb_build_object('sha256',session.declared_sha256,'size',session.size_bytes,'mime',session.mime_type);
            END IF;
        END IF;
        IF op.object_id IS NOT NULL THEN
            SELECT * INTO obj FROM file_objects WHERE id=op.object_id;
            IF NOT FOUND THEN RETURN NULL; END IF;
            input := input || jsonb_build_object('object_id',obj.id,'content_generation',obj.content_generation,'deletion_generation',obj.gc_generation);
            IF op.operation_type='object.delete' THEN
                IF obj.status<>'deleting' OR obj.object_key IS DISTINCT FROM op.source_key THEN
                    RETURN '{"ignore":true}'::jsonb;
                END IF;
                input := input || jsonb_build_object('variant_keys',(
                    SELECT jsonb_agg(object_key ORDER BY object_key) FROM object_variants WHERE object_id=obj.id));
            END IF;
        END IF;
    WHEN 'object.verify_requested.v1' THEN
        SELECT * INTO session FROM upload_sessions WHERE id=aggregate_id;
        IF NOT FOUND THEN RETURN NULL; END IF;
        input := jsonb_build_object('session_id',session.id,'owner_id',session.user_id,
            'bucket',session.bucket,'key',session.object_key,'sha256',session.declared_sha256,
            'size',session.size_bytes,'mime',session.mime_type);
    WHEN 'object.ready.v1', 'media.thumbnail_requested.v1', 'object.gc_requested.v1' THEN
        SELECT * INTO obj FROM file_objects WHERE id=aggregate_id;
        IF NOT FOUND THEN RETURN NULL; END IF;
        IF obj.status<>'ready' OR (event_type='object.gc_requested.v1' AND obj.reference_count<>0) THEN
            RETURN '{"ignore":true}'::jsonb;
        END IF;
        input := jsonb_build_object('object_id',obj.id,'content_generation',obj.content_generation,
            'bucket',obj.bucket,'key',obj.object_key,'sha256',obj.sha256,'size',obj.size_bytes,'mime',obj.mime_type);
        IF event_type='object.gc_requested.v1' THEN
            input := input || jsonb_build_object('deletion_generation',obj.gc_generation);
            context := jsonb_build_object('gc_eligible_at',obj.gc_eligible_at);
        END IF;
    ELSE RETURN NULL;
    END CASE;
    RETURN context || jsonb_build_object('input',input);
END;
$$;

CREATE FUNCTION capture_core_outbox_task_context() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.task_context := core_outbox_task_context(NEW.event_type, NEW.aggregate_id, NEW.payload);
    RETURN NEW;
END;
$$;

CREATE TRIGGER capture_core_outbox_task_context
BEFORE INSERT ON outbox_events FOR EACH ROW
WHEN (NEW.event_type IN ('storage.operation_recover.v1','upload.operation_recover.v1',
    'object.verify_requested.v1','object.ready.v1','media.thumbnail_requested.v1','object.gc_requested.v1'))
EXECUTE FUNCTION capture_core_outbox_task_context();

UPDATE outbox_events SET task_context=core_outbox_task_context(event_type,aggregate_id,payload)
WHERE event_type IN ('storage.operation_recover.v1','upload.operation_recover.v1',
    'object.verify_requested.v1','object.ready.v1','media.thumbnail_requested.v1','object.gc_requested.v1');

COMMIT;
