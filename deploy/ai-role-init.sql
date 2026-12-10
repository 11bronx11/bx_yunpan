\set ON_ERROR_STOP on
\getenv query_password AI_QUERY_PASSWORD
\getenv commit_password AI_COMMIT_PASSWORD
\getenv ai_outbox_password AI_OUTBOX_PASSWORD

BEGIN;

-- These logins only held grants. Refuse to drop owned data on installations
-- where they were also used to create database objects.
DO $$
DECLARE old_role record;
BEGIN
    FOR old_role IN
        SELECT oid,rolname FROM pg_roles
        WHERE rolname IN ('yunpan_ai_compute','yunpan_ai_cache_source','yunpan_ai_cache_receipt')
    LOOP
        IF EXISTS (SELECT 1 FROM pg_shdepend
                   WHERE refclassid='pg_authid'::regclass AND refobjid=old_role.oid AND deptype='o') THEN
            RAISE EXCEPTION 'retired AI role % owns database objects', old_role.rolname;
        END IF;
        EXECUTE format('DROP OWNED BY %I RESTRICT',old_role.rolname);
        EXECUTE format('DROP ROLE %I',old_role.rolname);
    END LOOP;
END;
$$;

SELECT 'CREATE ROLE yunpan_ai_query LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_query') \gexec
SELECT 'CREATE ROLE yunpan_ai_commit LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_commit') \gexec
SELECT 'CREATE ROLE yunpan_ai_outbox LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_outbox') \gexec
ALTER ROLE yunpan_ai_query PASSWORD :'query_password';
ALTER ROLE yunpan_ai_commit PASSWORD :'commit_password';
SELECT format('ALTER ROLE yunpan_ai_outbox PASSWORD %L', :'ai_outbox_password') WHERE :'ai_outbox_password'<>'' \gexec

REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO yunpan_ai_query,yunpan_ai_commit,yunpan_ai_outbox;

GRANT SELECT ON ai_published_objects,ai_published_sources,ai_published_blocks,ai_published_content,
    ai_published_parents,ai_published_children,ai_published_sets,ai_published_vectors,ai_published_summaries,
    ai_published_capabilities,ai_published_targets,ai_published_projections,ai_published_orphan_projections,
    ai_published_read_versions,ai_published_cache_domain,ai_published_jobs TO yunpan_ai_query;
REVOKE ALL ON ai_summary_nodes FROM yunpan_ai_query;
ALTER ROLE yunpan_ai_query SET default_transaction_read_only=on;

GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA public TO yunpan_ai_commit;
GRANT USAGE,SELECT ON ALL SEQUENCES IN SCHEMA public TO yunpan_ai_commit;

GRANT SELECT ON ai_task_outbox TO yunpan_ai_outbox;
ALTER ROLE yunpan_ai_outbox SET default_transaction_read_only=on;

COMMIT;
