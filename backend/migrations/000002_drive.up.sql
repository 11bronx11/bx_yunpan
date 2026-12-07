BEGIN;

CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE folders (
    id uuid NOT NULL,
    owner_id uuid NOT NULL,
    parent_id uuid,
    name varchar(255) NOT NULL,
    name_normalized varchar(255) NOT NULL,
    deleted_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT folders_version_check CHECK (version > 0),
    CONSTRAINT folders_pkey PRIMARY KEY (id),
    CONSTRAINT folders_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE,
    CONSTRAINT folders_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES folders(id)
);
CREATE INDEX idx_folders_parent_active ON folders (owner_id, parent_id) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX uq_folders_active_name ON folders (owner_id, parent_id, name_normalized) WHERE ((parent_id IS NOT NULL) AND (deleted_at IS NULL));
CREATE UNIQUE INDEX uq_folders_root ON folders (owner_id) WHERE ((parent_id IS NULL) AND (deleted_at IS NULL));

CREATE TABLE file_objects (
    id uuid NOT NULL,
    sha256 char(64) NOT NULL,
    size_bytes bigint NOT NULL,
    mime_type varchar(255) NOT NULL,
    bucket varchar(128) NOT NULL,
    object_key varchar(1024) NOT NULL,
    status varchar(32) NOT NULL,
    reference_count bigint NOT NULL DEFAULT 0,
    verified_at timestamptz,
    deleted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    version bigint NOT NULL DEFAULT 1,
    content_generation bigint NOT NULL DEFAULT 1,
    gc_generation bigint NOT NULL DEFAULT 0,
    gc_eligible_at timestamptz,
    CONSTRAINT file_objects_content_generation_check CHECK (content_generation > 0),
    CONSTRAINT file_objects_reference_count_check CHECK (reference_count >= 0),
    CONSTRAINT file_objects_size_bytes_check CHECK (size_bytes >= 0),
    CONSTRAINT file_objects_status_check CHECK (status IN ('ready', 'deleting', 'deleted')),
    CONSTRAINT file_objects_version_check CHECK (version > 0),
    CONSTRAINT file_objects_object_key_key UNIQUE (object_key),
    CONSTRAINT file_objects_pkey PRIMARY KEY (id),
    CONSTRAINT file_objects_sha256_size_bytes_key UNIQUE (sha256, size_bytes)
);
CREATE INDEX idx_file_objects_gc ON file_objects (status, reference_count, updated_at) WHERE status IN ('ready', 'deleting');

CREATE TABLE file_entries (
    id uuid NOT NULL,
    owner_id uuid NOT NULL,
    folder_id uuid NOT NULL,
    object_id uuid NOT NULL,
    name varchar(255) NOT NULL,
    name_normalized varchar(255) NOT NULL,
    deleted_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT file_entries_version_check CHECK (version > 0),
    CONSTRAINT file_entries_pkey PRIMARY KEY (id),
    CONSTRAINT file_entries_folder_id_fkey FOREIGN KEY (folder_id) REFERENCES folders(id),
    CONSTRAINT file_entries_object_id_fkey FOREIGN KEY (object_id) REFERENCES file_objects(id),
    CONSTRAINT file_entries_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_file_entries_name_trgm ON file_entries USING gin (name_normalized gin_trgm_ops);
CREATE INDEX idx_file_entries_object_active ON file_entries (object_id) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX uq_file_entries_active_name ON file_entries (owner_id, folder_id, name_normalized) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX uq_file_entries_owner_object_active ON file_entries (owner_id, object_id) WHERE deleted_at IS NULL;

CREATE TABLE owner_content_epochs (
    owner_id uuid NOT NULL,
    content_epoch bigint NOT NULL DEFAULT 1,
    acl_epoch bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT owner_content_epochs_acl_epoch_check CHECK (acl_epoch > 0),
    CONSTRAINT owner_content_epochs_content_epoch_check CHECK (content_epoch > 0),
    CONSTRAINT owner_content_epochs_pkey PRIMARY KEY (owner_id),
    CONSTRAINT owner_content_epochs_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE owner_async_epochs (
    owner_id uuid NOT NULL,
    content_epoch bigint NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT owner_async_epochs_content_epoch_check CHECK (content_epoch >= 0),
    CONSTRAINT owner_async_epochs_pkey PRIMARY KEY (owner_id),
    CONSTRAINT owner_async_epochs_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id)
);

COMMIT;
