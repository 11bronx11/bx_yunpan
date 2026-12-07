BEGIN;

CREATE TABLE users (
    id uuid NOT NULL,
    username varchar(64) NOT NULL,
    username_normalized varchar(64) NOT NULL,
    email_normalized varchar(254),
    password_hash text NOT NULL,
    status smallint NOT NULL DEFAULT 1,
    quota_bytes bigint NOT NULL DEFAULT '10737418240'::bigint,
    used_logical_bytes bigint NOT NULL DEFAULT 0,
    reserved_bytes bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT users_check CHECK (((used_logical_bytes + reserved_bytes) <= quota_bytes)),
    CONSTRAINT users_quota_bytes_check CHECK (quota_bytes >= 0),
    CONSTRAINT users_reserved_bytes_check CHECK (reserved_bytes >= 0),
    CONSTRAINT users_status_check CHECK (status IN (1, 2)),
    CONSTRAINT users_used_logical_bytes_check CHECK (used_logical_bytes >= 0),
    CONSTRAINT users_email_normalized_key UNIQUE (email_normalized),
    CONSTRAINT users_pkey PRIMARY KEY (id),
    CONSTRAINT users_username_normalized_key UNIQUE (username_normalized)
);

CREATE TABLE refresh_sessions (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    token_hash bytea NOT NULL,
    family_id uuid NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT refresh_sessions_pkey PRIMARY KEY (id),
    CONSTRAINT refresh_sessions_token_hash_key UNIQUE (token_hash),
    CONSTRAINT refresh_sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_refresh_sessions_expires_at ON refresh_sessions (expires_at) WHERE revoked_at IS NULL;
CREATE INDEX idx_refresh_sessions_user_family ON refresh_sessions (user_id, family_id);

CREATE TABLE user_quota_usage (
    owner_id uuid NOT NULL,
    occupied_bytes bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT user_quota_usage_occupied_bytes_check CHECK (occupied_bytes >= 0),
    CONSTRAINT user_quota_usage_pkey PRIMARY KEY (owner_id),
    CONSTRAINT user_quota_usage_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES users(id)
);

COMMIT;
