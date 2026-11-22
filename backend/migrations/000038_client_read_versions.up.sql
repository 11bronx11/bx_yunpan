-- Baselines do not reconstruct historical revisions. Conditional reads remain
-- disabled until every writer has been upgraded and the backfill audited.
CREATE TABLE folder_read_versions (
    folder_id uuid PRIMARY KEY,
    owner_id uuid NOT NULL,
    children_revision bigint NOT NULL DEFAULT 1 CHECK (children_revision > 0),
    state text NOT NULL CHECK (state IN ('readable','deleted')),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX folder_read_versions_owner_idx ON folder_read_versions(owner_id);
CREATE TABLE owner_read_versions (
    owner_id uuid PRIMARY KEY,
    shares_revision bigint NOT NULL DEFAULT 1 CHECK (shares_revision > 0),
    tree_revision bigint NOT NULL DEFAULT 1 CHECK (tree_revision > 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE cache_domains (
    name text PRIMARY KEY,
    protocol_version integer NOT NULL DEFAULT 1 CHECK (protocol_version = 1),
    epoch uuid NOT NULL,
    conditional_enabled boolean NOT NULL DEFAULT false,
    configuration_revision bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO cache_domains(name,epoch) VALUES ('core',gen_random_uuid());
INSERT INTO owner_read_versions(owner_id) SELECT id FROM users ON CONFLICT DO NOTHING;
INSERT INTO folder_read_versions(folder_id,owner_id,state)
    SELECT id,owner_id,CASE WHEN deleted_at IS NULL THEN 'readable' ELSE 'deleted' END
    FROM folders ON CONFLICT DO NOTHING;
CREATE TABLE client_mutation_receipts (
    owner_id uuid NOT NULL,
    idempotency_key varchar(128) NOT NULL,
    action text NOT NULL,
    request_digest text NOT NULL,
    operation_id uuid NOT NULL UNIQUE,
    resource_id uuid,
    result jsonb,
    affected_versions jsonb NOT NULL DEFAULT '[]',
    sensitive_result_ciphertext bytea,
    response_status integer NOT NULL,
    epoch uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY(owner_id,idempotency_key)
);
CREATE INDEX client_mutation_receipts_expiry_idx ON client_mutation_receipts(expires_at);
CREATE TABLE cache_projection_receipts (
    task_id uuid PRIMARY KEY,
    semantic_key text NOT NULL,
    protocol_version integer NOT NULL,
    input_digest text NOT NULL,
    source text NOT NULL CHECK(source = 'core'),
    outcome text NOT NULL,
    covered_scopes jsonb NOT NULL,
    completed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE upload_sessions ADD COLUMN completed_directory_revision bigint CHECK(completed_directory_revision > 0), ADD COLUMN completed_cache_epoch uuid;
CREATE INDEX shares_read_boundary_idx ON shares(owner_id,expires_at)
    WHERE source_deleted_at IS NULL AND revoked_at IS NULL AND expires_at IS NOT NULL;
