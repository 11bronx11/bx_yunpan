BEGIN;

CREATE TABLE ai_commit_receipts (
    result_id uuid NOT NULL,
    task_id uuid NOT NULL,
    generation bigint NOT NULL,
    input_digest text NOT NULL,
    result_digest text NOT NULL,
    artifact_hash text NOT NULL,
    effect_kind text NOT NULL,
    outcome text NOT NULL,
    published_refs jsonb NOT NULL DEFAULT '{}'::jsonb,
    revision bigint NOT NULL DEFAULT 1,
    committed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    protocol_version integer NOT NULL DEFAULT 3,
    object_id uuid,
    content_generation bigint,
    contract_version integer NOT NULL DEFAULT 1,
    CONSTRAINT ai_commit_receipts_outcome_check CHECK ((outcome = ANY (ARRAY['succeeded', 'superseded', 'rejected', 'failed']))),
    CONSTRAINT ai_commit_receipts_pkey PRIMARY KEY (result_id)
);
CREATE INDEX ai_receipt_object ON ai_commit_receipts (object_id, content_generation, committed_at);
CREATE UNIQUE INDEX ai_receipt_v3_task ON ai_commit_receipts (task_id) WHERE (protocol_version = 3);

CREATE TABLE ai_summary_nodes (
    node_id uuid NOT NULL,
    task_id uuid NOT NULL,
    input_digest text NOT NULL,
    object_id uuid NOT NULL,
    content_generation bigint NOT NULL,
    source_id uuid NOT NULL,
    profile_digest text NOT NULL,
    algorithm text NOT NULL,
    level integer NOT NULL,
    "position" integer NOT NULL,
    input_hash text NOT NULL,
    data jsonb NOT NULL,
    data_hash text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ai_summary_nodes_data_check CHECK ((octet_length((data)::text) <= 1048576)),
    CONSTRAINT ai_summary_nodes_pkey PRIMARY KEY (node_id)
);
CREATE INDEX ai_summary_nodes_task ON ai_summary_nodes (task_id, created_at);

COMMIT;
