BEGIN;

CREATE TABLE control_settings (
    key text NOT NULL,
    value text NOT NULL,
    CONSTRAINT control_settings_protocol_check CHECK (key <> 'coordination_protocol' OR value = 'v3'),
    CONSTRAINT control_settings_pkey PRIMARY KEY (key)
);

CREATE TABLE module_leases (
    name text NOT NULL,
    holder text NOT NULL,
    token uuid NOT NULL,
    lease_until timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT module_leases_pkey PRIMARY KEY (name)
);

CREATE TABLE relay_positions (
    source text NOT NULL,
    last_xid xid8 NOT NULL DEFAULT '0'::xid8,
    last_seq bigint NOT NULL DEFAULT 0,
    version bigint NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT relay_positions_pkey PRIMARY KEY (source)
);

CREATE TABLE event_inbox (
    id uuid NOT NULL,
    event_type text NOT NULL,
    aggregate_id uuid NOT NULL,
    input_digest text NOT NULL,
    payload jsonb NOT NULL,
    plan jsonb NOT NULL,
    status text NOT NULL,
    reason text NOT NULL DEFAULT '',
    source_xid xid8 NOT NULL,
    source_seq bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    plan_version integer NOT NULL DEFAULT 1,
    CONSTRAINT event_inbox_status_check CHECK ((status = ANY (ARRAY['accepted', 'quarantined']))),
    CONSTRAINT event_inbox_pkey PRIMARY KEY (id)
);
CREATE INDEX inbox_retention ON event_inbox (created_at, id) WHERE (status = 'accepted');

CREATE TABLE scan_positions (
    name text NOT NULL,
    cursor_time timestamptz NOT NULL DEFAULT '1970-01-01 00:00:00+00'::timestamptz,
    cursor_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000'::uuid,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT scan_positions_pkey PRIMARY KEY (name)
);

CREATE TABLE quarantines (
    identity text NOT NULL,
    task_id uuid,
    reason text NOT NULL,
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT quarantines_pkey PRIMARY KEY (identity)
);

INSERT INTO control_settings(key, value) VALUES ('coordination_protocol', 'v3');

COMMIT;
