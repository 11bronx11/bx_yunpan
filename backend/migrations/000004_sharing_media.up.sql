BEGIN;

CREATE TABLE shares (
    id uuid NOT NULL,
    owner_id uuid NOT NULL,
    file_entry_id uuid NOT NULL,
    key_hash bytea NOT NULL,
    expires_at timestamptz,
    revoked_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    file_name varchar(255) NOT NULL DEFAULT '',
    mime_type varchar(255) NOT NULL DEFAULT 'application/octet-stream',
    source_deleted_at timestamptz,
    CONSTRAINT shares_key_hash_key UNIQUE (key_hash),
    CONSTRAINT shares_pkey PRIMARY KEY (id),
    CONSTRAINT shares_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_shares_live_source ON shares (file_entry_id) WHERE source_deleted_at IS NULL;
CREATE INDEX idx_shares_owner_created ON shares (owner_id, created_at DESC);
CREATE INDEX idx_shares_owner_page ON shares (owner_id, created_at DESC, id DESC);
CREATE INDEX shares_read_boundary_idx ON shares (owner_id, expires_at) WHERE ((source_deleted_at IS NULL) AND (revoked_at IS NULL) AND (expires_at IS NOT NULL));

CREATE TABLE share_imports (
    id uuid NOT NULL,
    share_id uuid NOT NULL,
    user_id uuid NOT NULL,
    target_folder_id uuid NOT NULL,
    imported_entry_id uuid NOT NULL,
    idempotency_key varchar(128) NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT share_imports_pkey PRIMARY KEY (id),
    CONSTRAINT share_imports_user_id_share_id_idempotency_key_key UNIQUE (user_id, share_id, idempotency_key),
    CONSTRAINT share_imports_imported_entry_id_fkey FOREIGN KEY (imported_entry_id) REFERENCES file_entries(id),
    CONSTRAINT share_imports_share_id_fkey FOREIGN KEY (share_id) REFERENCES shares(id),
    CONSTRAINT share_imports_target_folder_id_fkey FOREIGN KEY (target_folder_id) REFERENCES folders(id),
    CONSTRAINT share_imports_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE object_variants (
    id uuid NOT NULL,
    object_id uuid NOT NULL,
    variant_type varchar(64) NOT NULL,
    object_key varchar(1024) NOT NULL,
    mime_type varchar(255) NOT NULL,
    width integer,
    height integer,
    pipeline_version varchar(64) NOT NULL,
    status varchar(32) NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT object_variants_object_id_variant_type_pipeline_version_key UNIQUE (object_id, variant_type, pipeline_version),
    CONSTRAINT object_variants_object_key_key UNIQUE (object_key),
    CONSTRAINT object_variants_pkey PRIMARY KEY (id),
    CONSTRAINT object_variants_object_id_fkey FOREIGN KEY (object_id) REFERENCES file_objects(id) ON DELETE CASCADE
);

COMMIT;
