BEGIN;

DROP VIEW ai_published_vectors;

DROP VIEW ai_published_summaries;

DROP VIEW ai_published_sets;

DROP VIEW ai_published_parents;

DROP VIEW ai_published_children;

DROP VIEW ai_published_content;

DROP VIEW ai_published_blocks;

DROP VIEW ai_published_sources;

ALTER TABLE ai_objects DROP CONSTRAINT ai_active_vectors;

ALTER TABLE ai_objects DROP CONSTRAINT ai_active_summary;

ALTER TABLE ai_objects DROP CONSTRAINT ai_active_source;

ALTER TABLE ai_objects DROP CONSTRAINT ai_active_content;

ALTER TABLE ai_summaries DROP CONSTRAINT ai_summaries_object_id_content_generation_source_id_fkey;

ALTER TABLE ai_sources DROP CONSTRAINT ai_sources_object_id_content_generation_fkey;

ALTER TABLE ai_source_blocks DROP CONSTRAINT ai_source_blocks_source_id_fkey;

ALTER TABLE ai_parent_chunks DROP CONSTRAINT ai_parent_chunks_content_version_id_fkey;

ALTER TABLE ai_embedding_sets DROP CONSTRAINT ai_embedding_sets_object_id_content_generation_content_ver_fkey;

ALTER TABLE ai_content_versions DROP CONSTRAINT ai_content_versions_object_id_content_generation_source_id_fkey;

ALTER TABLE ai_chunk_vectors DROP CONSTRAINT ai_chunk_vectors_content_version_id_embedding_set_id_fkey;

ALTER TABLE ai_chunk_vectors DROP CONSTRAINT ai_chunk_vectors_content_version_id_child_id_fkey;

ALTER TABLE ai_child_chunks DROP CONSTRAINT ai_child_chunks_content_version_id_parent_id_fkey;

ALTER TABLE ai_child_chunks DROP CONSTRAINT ai_child_chunks_content_version_id_fkey;

DROP TABLE ai_summaries;

DROP TABLE ai_chunk_vectors;

DROP TABLE ai_embedding_sets;

DROP TABLE ai_child_chunks;

DROP TABLE ai_parent_chunks;

DROP TABLE ai_content_versions;

DROP TABLE ai_source_blocks;

DROP TABLE ai_sources;

DROP FUNCTION ai_child_fts_update();

DROP FUNCTION ai_fts_query(text);

DROP FUNCTION ai_fts_text(text);

DROP FUNCTION ai_search_terms(text, boolean);

COMMIT;
