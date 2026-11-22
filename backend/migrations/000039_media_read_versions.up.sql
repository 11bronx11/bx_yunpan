CREATE TABLE media_read_versions (
    object_id uuid PRIMARY KEY,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision > 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
INSERT INTO media_read_versions(object_id) SELECT id FROM file_objects ON CONFLICT DO NOTHING;
