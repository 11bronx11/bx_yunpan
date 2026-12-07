BEGIN;

DROP VIEW ai_published_capabilities;

DROP VIEW ai_published_objects;

DROP TABLE ai_capability_status;

DROP TABLE ai_objects;

DROP FUNCTION fence_ai_content_writer();

DROP FUNCTION fence_ai_publication_writer();

COMMIT;
