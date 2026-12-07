BEGIN;

CREATE FUNCTION fence_coordination_writer() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF current_setting('bx.coordination_protocol', true) IS DISTINCT FROM 'v3' THEN
  RAISE EXCEPTION 'control tasks require a v3 writer';
 END IF;
 RETURN NEW;
END $$;

CREATE TABLE tasks (
    id uuid NOT NULL,
    semantic_key text NOT NULL,
    kind text NOT NULL,
    contract_version integer NOT NULL DEFAULT 1,
    input_digest text NOT NULL,
    input jsonb NOT NULL,
    queue text NOT NULL,
    owner_key text NOT NULL,
    resource_key text NOT NULL,
    shard_key text NOT NULL,
    state text NOT NULL,
    version bigint NOT NULL DEFAULT 1,
    generation bigint NOT NULL DEFAULT 0,
    dispatch_generation bigint NOT NULL DEFAULT 0,
    token uuid,
    lease_until timestamptz,
    not_before timestamptz NOT NULL,
    deadline timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    max_attempts integer NOT NULL DEFAULT 12,
    dispatches integer NOT NULL DEFAULT 0,
    max_dispatches integer NOT NULL DEFAULT 20,
    timeout_ms bigint NOT NULL,
    parent_id uuid,
    last_error text NOT NULL DEFAULT '',
    trace jsonb NOT NULL DEFAULT '{}'::jsonb,
    started_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    stopped_at timestamptz,
    effect_target text NOT NULL DEFAULT 'core',
    protocol_version integer NOT NULL DEFAULT 3 CHECK (protocol_version = 3),
    outcome text NOT NULL DEFAULT '',
    phase text NOT NULL DEFAULT 'execute',
    dispatch_state text NOT NULL DEFAULT 'pending',
    dispatch_not_before timestamptz NOT NULL DEFAULT clock_timestamp(),
    publish_token uuid,
    publish_lease_until timestamptz,
    publish_confirmed_at timestamptz,
    receipt_check_claimed boolean NOT NULL DEFAULT false,
    receipt_check_deadline timestamptz,
    CONSTRAINT tasks_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT tasks_dispatch_state_check CHECK ((dispatch_state = ANY (ARRAY['pending', 'publishing', 'confirmed', 'consumed', 'stopped']))),
    CONSTRAINT tasks_effect_target_check CHECK ((effect_target = ANY (ARRAY['none', 'core', 'ai']))),
    CONSTRAINT tasks_max_attempts_check CHECK ((max_attempts > 0)),
    CONSTRAINT tasks_phase_check CHECK ((phase = ANY (ARRAY['execute', 'reconcile']))),
    CONSTRAINT tasks_state_check CHECK (state IN ('pending', 'running', 'done', 'stopped')),
    CONSTRAINT tasks_pkey PRIMARY KEY (id),
    CONSTRAINT tasks_semantic_key_key UNIQUE (semantic_key)
);
CREATE INDEX tasks_parent ON tasks (parent_id) WHERE (parent_id IS NOT NULL);
CREATE INDEX tasks_retention ON tasks (updated_at, id) WHERE (state = ANY (ARRAY['succeeded', 'superseded', 'rejected', 'failed']));
CREATE INDEX tasks_v3_execute_deadline ON tasks (deadline, id) WHERE ((protocol_version = 3) AND (state = 'pending') AND (phase = 'execute'));
CREATE INDEX tasks_v3_exhausted_budget ON tasks (id) WHERE ((protocol_version = 3) AND (state = 'pending') AND (((phase = 'execute') AND (attempts >= max_attempts)) OR ((dispatch_state = ANY (ARRAY['pending', 'publishing'])) AND (dispatches >= max_dispatches))));
CREATE INDEX tasks_v3_publish_due ON tasks (queue, dispatch_not_before, id) WHERE ((protocol_version = 3) AND (state = 'pending') AND (dispatch_state = ANY (ARRAY['pending', 'publishing'])));
CREATE INDEX tasks_v3_receipt_deadline ON tasks (receipt_check_deadline, id) WHERE ((protocol_version = 3) AND (state = 'pending') AND (phase = 'reconcile'));
CREATE INDEX tasks_v3_running ON tasks (lease_until, id) WHERE ((protocol_version = 3) AND (state = 'running'));

CREATE TABLE task_sources (
    task_id uuid NOT NULL,
    source_key text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT task_sources_pkey PRIMARY KEY (task_id, source_key)
);
CREATE INDEX task_sources_by_source ON task_sources (source_key, task_id);

ALTER TABLE ONLY task_sources
    ADD CONSTRAINT task_sources_task_id_fkey FOREIGN KEY (task_id) REFERENCES tasks(id);

ALTER TABLE ONLY tasks
    ADD CONSTRAINT tasks_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES tasks(id);

CREATE TRIGGER coordination_writer BEFORE INSERT OR UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION fence_coordination_writer();

COMMIT;
