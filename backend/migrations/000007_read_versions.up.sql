BEGIN;

CREATE TABLE folder_read_versions (
    folder_id uuid NOT NULL,
    owner_id uuid NOT NULL,
    children_revision bigint NOT NULL DEFAULT 1,
    state text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT folder_read_versions_children_revision_check CHECK (children_revision > 0),
    CONSTRAINT folder_read_versions_state_check CHECK (state IN ('readable', 'deleted')),
    CONSTRAINT folder_read_versions_pkey PRIMARY KEY (folder_id)
);
CREATE INDEX folder_read_versions_owner_idx ON folder_read_versions (owner_id);

CREATE TABLE owner_read_versions (
    owner_id uuid NOT NULL,
    shares_revision bigint NOT NULL DEFAULT 1,
    tree_revision bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT owner_read_versions_shares_revision_check CHECK (shares_revision > 0),
    CONSTRAINT owner_read_versions_tree_revision_check CHECK (tree_revision > 0),
    CONSTRAINT owner_read_versions_pkey PRIMARY KEY (owner_id)
);

CREATE TABLE media_read_versions (
    object_id uuid NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT media_read_versions_revision_check CHECK (revision > 0),
    CONSTRAINT media_read_versions_pkey PRIMARY KEY (object_id)
);

CREATE TABLE cache_domains (
    name text NOT NULL,
    protocol_version integer NOT NULL DEFAULT 1,
    epoch uuid NOT NULL,
    conditional_enabled boolean NOT NULL DEFAULT false,
    configuration_revision bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT cache_domains_protocol_version_check CHECK (protocol_version = 1),
    CONSTRAINT cache_domains_pkey PRIMARY KEY (name)
);

CREATE TABLE client_mutation_receipts (
    owner_id uuid NOT NULL,
    idempotency_key varchar(128) NOT NULL,
    action text NOT NULL,
    request_digest text NOT NULL,
    operation_id uuid NOT NULL,
    resource_id uuid,
    result jsonb,
    affected_versions jsonb NOT NULL DEFAULT '[]'::jsonb,
    sensitive_result_ciphertext bytea,
    response_status integer NOT NULL,
    epoch uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    CONSTRAINT client_mutation_receipts_operation_id_key UNIQUE (operation_id),
    CONSTRAINT client_mutation_receipts_pkey PRIMARY KEY (owner_id, idempotency_key)
);
CREATE INDEX client_mutation_receipts_expiry_idx ON client_mutation_receipts (expires_at);

CREATE TABLE cache_projection_receipts (
    task_id uuid NOT NULL,
    semantic_key text NOT NULL,
    protocol_version integer NOT NULL,
    input_digest text NOT NULL,
    source text NOT NULL,
    outcome text NOT NULL,
    covered_scopes jsonb NOT NULL,
    completed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT cache_projection_receipts_source_check CHECK (source = 'core'),
    CONSTRAINT cache_projection_receipts_pkey PRIMARY KEY (task_id)
);

INSERT INTO cache_domains(name, epoch) VALUES ('core', gen_random_uuid());

COMMIT;
