-- Only for empty isolated migration tests; operational rollback disables 304.
DROP INDEX shares_read_boundary_idx;
ALTER TABLE upload_sessions DROP COLUMN completed_directory_revision, DROP COLUMN completed_cache_epoch;
DROP TABLE cache_projection_receipts;
DROP TABLE client_mutation_receipts;
DROP TABLE cache_domains;
DROP TABLE owner_read_versions;
DROP TABLE folder_read_versions;
