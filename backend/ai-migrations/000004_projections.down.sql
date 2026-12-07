BEGIN;

DROP VIEW ai_published_targets;

DROP VIEW ai_published_projections;

DROP VIEW ai_published_orphan_projections;

DROP VIEW ai_projection_catalog;

DROP TABLE ai_orphan_projections;

DROP TABLE ai_projection_states;

DROP TABLE ai_projection_targets;

COMMIT;
