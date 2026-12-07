BEGIN;

CREATE TABLE outbox_events (
    id uuid NOT NULL,
    aggregate_type varchar(64) NOT NULL,
    aggregate_id uuid NOT NULL,
    event_type varchar(128) NOT NULL,
    event_version integer NOT NULL,
    payload jsonb NOT NULL,
    status varchar(32) NOT NULL DEFAULT 'pending',
    available_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    attempt integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    trace_context jsonb,
    message_kind varchar(32),
    aggregate_version bigint,
    producer varchar(128),
    occurred_at timestamptz,
    seq bigserial,
    event_xid xid8 NOT NULL DEFAULT pg_current_xact_id(),
    CONSTRAINT outbox_events_aggregate_version_check CHECK (((aggregate_version IS NULL) OR (aggregate_version > 0))),
    CONSTRAINT outbox_events_message_kind_check CHECK (((message_kind IS NULL) OR (message_kind IN ('domain_event', 'command')))),
    CONSTRAINT outbox_events_status_check CHECK (status IN ('pending', 'published', 'failed')),
    CONSTRAINT outbox_events_pkey PRIMARY KEY (id)
);
COMMENT ON COLUMN outbox_events.event_version IS 'Payload schema version.';
COMMENT ON COLUMN outbox_events.trace_context IS 'W3C traceparent/tracestate injected at business-transaction time so async consumers can continue the trace.';
COMMENT ON COLUMN outbox_events.aggregate_version IS 'Committed aggregate version at event creation; NULL means unknown for legacy rows.';
CREATE INDEX idx_outbox_dispatch ON outbox_events (status, available_at, created_at);
CREATE INDEX outbox_events_safe_position ON outbox_events (event_xid, seq);
CREATE UNIQUE INDEX outbox_events_seq ON outbox_events (seq);

COMMIT;
