\set ON_ERROR_STOP on
\getenv query_password AI_QUERY_PASSWORD
\getenv compute_password AI_COMPUTE_PASSWORD
\getenv commit_password AI_COMMIT_PASSWORD
SELECT 'CREATE ROLE yunpan_ai_query LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_query') \gexec
SELECT 'CREATE ROLE yunpan_ai_compute LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_compute') \gexec
SELECT 'CREATE ROLE yunpan_ai_commit LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_commit') \gexec
ALTER ROLE yunpan_ai_query PASSWORD :'query_password';
ALTER ROLE yunpan_ai_compute PASSWORD :'compute_password';
ALTER ROLE yunpan_ai_commit PASSWORD :'commit_password';
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO yunpan_ai_query,yunpan_ai_compute,yunpan_ai_commit;
GRANT SELECT ON ai_published_objects,ai_published_sources,ai_published_blocks,ai_published_content,ai_published_parents,ai_published_children,ai_published_sets,ai_published_vectors,ai_published_summaries,ai_published_capabilities,ai_published_targets,ai_published_projections TO yunpan_ai_query,yunpan_ai_compute;
GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA public TO yunpan_ai_commit;
ALTER ROLE yunpan_ai_query SET default_transaction_read_only=on;

GRANT SELECT ON ai_projection_catalog TO yunpan_ai_compute;
GRANT SELECT ON ai_published_orphan_projections TO yunpan_ai_query,yunpan_ai_compute;

-- Summary nodes are accessible only to the publication role.
REVOKE ALL ON ai_summary_nodes FROM yunpan_ai_query,yunpan_ai_compute;
GRANT SELECT,INSERT,UPDATE,DELETE ON ai_summary_nodes TO yunpan_ai_commit;

GRANT SELECT ON ai_published_read_versions,ai_published_cache_domain TO yunpan_ai_query,yunpan_ai_compute;

\getenv cache_source_password AI_CACHE_SOURCE_PASSWORD
\getenv cache_receipt_password AI_CACHE_RECEIPT_PASSWORD
SELECT 'CREATE ROLE yunpan_ai_cache_source LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_cache_source') \gexec
SELECT 'CREATE ROLE yunpan_ai_cache_receipt LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_cache_receipt') \gexec
SELECT format('ALTER ROLE yunpan_ai_cache_source PASSWORD %L', :'cache_source_password') WHERE :'cache_source_password'<>'' \gexec
SELECT format('ALTER ROLE yunpan_ai_cache_receipt PASSWORD %L', :'cache_receipt_password') WHERE :'cache_receipt_password'<>'' \gexec
GRANT USAGE ON SCHEMA public TO yunpan_ai_cache_source,yunpan_ai_cache_receipt;
GRANT SELECT ON ai_published_read_versions,cache_domains,cache_projection_receipts TO yunpan_ai_cache_source;
REVOKE SELECT ON ai_cache_projection_outbox,ai_task_outbox FROM yunpan_ai_cache_source;
ALTER ROLE yunpan_ai_cache_source SET default_transaction_read_only=on;
GRANT SELECT,INSERT ON cache_projection_receipts TO yunpan_ai_cache_receipt;
REVOKE UPDATE,DELETE ON cache_projection_receipts FROM yunpan_ai_cache_receipt;
GRANT USAGE,SELECT ON ALL SEQUENCES IN SCHEMA public TO yunpan_ai_commit;

GRANT SELECT,DELETE ON ai_cache_projection_outbox TO yunpan_ai_cache_receipt;

GRANT SELECT ON ai_published_jobs TO yunpan_ai_query;
\getenv ai_outbox_password AI_OUTBOX_PASSWORD
SELECT 'CREATE ROLE yunpan_ai_outbox LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_outbox') \gexec
SELECT format('ALTER ROLE yunpan_ai_outbox PASSWORD %L', :'ai_outbox_password') WHERE :'ai_outbox_password'<>'' \gexec
GRANT USAGE ON SCHEMA public TO yunpan_ai_outbox;
GRANT SELECT ON ai_cache_projection_outbox,ai_task_outbox TO yunpan_ai_outbox;
ALTER ROLE yunpan_ai_outbox SET default_transaction_read_only=on;
