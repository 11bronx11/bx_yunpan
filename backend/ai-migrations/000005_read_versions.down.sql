BEGIN;

DROP TRIGGER ai_vectors_read_revision ON ai_embedding_sets;

DROP TRIGGER ai_summaries_read_revision ON ai_summaries;

DROP TRIGGER ai_sources_read_revision ON ai_sources;

DROP TRIGGER ai_objects_read_revision ON ai_objects;

DROP TRIGGER ai_content_read_revision ON ai_content_versions;

DROP TRIGGER ai_capabilities_read_revision ON ai_capability_status;

DROP VIEW ai_published_read_versions;

DROP VIEW ai_published_cache_domain;

DROP TABLE cache_projection_receipts;

DROP TABLE ai_cache_projection_outbox;

DROP TABLE ai_read_versions;

DROP TABLE cache_domains;

DROP FUNCTION ai_touch_read_version();

COMMIT;
