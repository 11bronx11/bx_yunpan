BEGIN;

CREATE TABLE upload_sessions (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    folder_id uuid NOT NULL,
    filename varchar(255) NOT NULL,
    filename_normalized varchar(255) NOT NULL,
    declared_sha256 char(64) NOT NULL,
    mime_type varchar(255) NOT NULL,
    size_bytes bigint NOT NULL,
    reserved_bytes bigint NOT NULL,
    bucket varchar(128) NOT NULL,
    object_key varchar(1024) NOT NULL,
    storage_upload_id varchar(512) NOT NULL,
    part_size bigint NOT NULL,
    part_count integer NOT NULL,
    status varchar(32) NOT NULL,
    idempotency_key varchar(128) NOT NULL,
    completed_object_id uuid,
    completed_entry_id uuid,
    error_code varchar(128),
    expires_at timestamptz NOT NULL,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    completed_directory_revision bigint,
    completed_cache_epoch uuid,
    CONSTRAINT upload_sessions_completed_directory_revision_check CHECK (completed_directory_revision > 0),
    CONSTRAINT upload_sessions_reserved_bytes_check CHECK (reserved_bytes >= 0),
    CONSTRAINT upload_sessions_size_bytes_check CHECK (size_bytes >= 0),
    CONSTRAINT upload_sessions_status_check CHECK (status IN ('initializing', 'created', 'uploading', 'completing', 'verifying', 'completed', 'failed', 'aborted', 'expired')),
    CONSTRAINT upload_sessions_pkey PRIMARY KEY (id),
    CONSTRAINT upload_sessions_user_id_idempotency_key_key UNIQUE (user_id, idempotency_key),
    CONSTRAINT upload_sessions_completed_entry_id_fkey FOREIGN KEY (completed_entry_id) REFERENCES file_entries(id),
    CONSTRAINT upload_sessions_completed_object_id_fkey FOREIGN KEY (completed_object_id) REFERENCES file_objects(id),
    CONSTRAINT upload_sessions_folder_id_fkey FOREIGN KEY (folder_id) REFERENCES folders(id),
    CONSTRAINT upload_sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_upload_sessions_active ON upload_sessions (user_id, status, expires_at, created_at DESC) WHERE status IN ('initializing', 'created', 'uploading', 'completing', 'verifying');
CREATE INDEX idx_upload_sessions_name_active ON upload_sessions (user_id, folder_id, filename_normalized, expires_at) WHERE status IN ('initializing', 'created', 'uploading', 'completing', 'verifying');
CREATE INDEX upload_sessions_expiry_keyset ON upload_sessions (expires_at, id) WHERE status IN ('initializing', 'created', 'uploading');

CREATE TABLE upload_parts (
    session_id uuid NOT NULL,
    part_number integer NOT NULL,
    etag varchar(512) NOT NULL,
    size_bytes bigint NOT NULL,
    checksum varchar(512),
    completed_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT upload_parts_part_number_check CHECK (part_number > 0),
    CONSTRAINT upload_parts_size_bytes_check CHECK (size_bytes >= 0),
    CONSTRAINT upload_parts_pkey PRIMARY KEY (session_id, part_number),
    CONSTRAINT upload_parts_session_id_fkey FOREIGN KEY (session_id) REFERENCES upload_sessions(id) ON DELETE CASCADE
);

CREATE TABLE storage_operations (
    id uuid NOT NULL,
    operation_type varchar(64) NOT NULL,
    idempotency_key varchar(512) NOT NULL,
    upload_session_id uuid,
    object_id uuid,
    source_bucket varchar(255),
    source_key varchar(1024),
    target_bucket varchar(255),
    target_key varchar(1024),
    storage_upload_id varchar(255),
    state varchar(32) NOT NULL DEFAULT 'pending',
    attempt integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    lease_token uuid,
    CONSTRAINT storage_operations_attempt_check CHECK (attempt >= 0),
    CONSTRAINT storage_operations_operation_type_check CHECK (operation_type IN ('multipart.create', 'multipart.complete', 'multipart.abort', 'multipart.sweep', 'canonical.ensure', 'staging.delete', 'object.delete', 'variant.delete')),
    CONSTRAINT storage_operations_state_check CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'dead')),
    CONSTRAINT storage_operations_idempotency_key_key UNIQUE (idempotency_key),
    CONSTRAINT storage_operations_pkey PRIMARY KEY (id),
    CONSTRAINT storage_operations_object_id_fkey FOREIGN KEY (object_id) REFERENCES file_objects(id) ON DELETE CASCADE,
    CONSTRAINT storage_operations_upload_session_id_fkey FOREIGN KEY (upload_session_id) REFERENCES upload_sessions(id) ON DELETE CASCADE
);
COMMENT ON TABLE storage_operations IS 'Durable, idempotent external object-storage operations; contains no credentials, URLs, or content.';
CREATE INDEX idx_storage_operations_claim ON storage_operations (state, available_at, lease_until, created_at);
CREATE INDEX idx_storage_operations_lease ON storage_operations (lease_until, updated_at) WHERE state = 'running';
CREATE INDEX idx_storage_operations_object ON storage_operations (object_id, operation_type, state);
CREATE INDEX idx_storage_operations_ready ON storage_operations (operation_type, available_at, created_at) WHERE state IN ('pending', 'failed');
CREATE INDEX idx_storage_operations_upload ON storage_operations (upload_session_id, operation_type, state);

COMMIT;
