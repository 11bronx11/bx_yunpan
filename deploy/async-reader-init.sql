-- psql variables come from environment inside the init container. No passwords
-- are printed, and existing business data is untouched.
SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', :'reader', :'reader_password')
WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname=:'reader') \gexec
SELECT format('GRANT CONNECT ON DATABASE %I TO %I', current_database(), :'reader') \gexec
SELECT format('GRANT USAGE ON SCHEMA public TO %I', :'reader') \gexec
SELECT format('GRANT SELECT ON ALL TABLES IN SCHEMA public TO %I', :'reader') \gexec
SELECT format('ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO %I', :'reader') \gexec

-- The cache adapter writes only immutable projection receipts, never domain data.
\getenv cache_receipt_password CACHE_RECEIPT_PASSWORD
SELECT 'CREATE ROLE yunpan_cache_receipt LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_cache_receipt') \gexec
SELECT format('ALTER ROLE yunpan_cache_receipt PASSWORD %L', :'cache_receipt_password') WHERE :'cache_receipt_password'<>'' \gexec
GRANT USAGE ON SCHEMA public TO yunpan_cache_receipt;
GRANT SELECT,INSERT ON cache_projection_receipts TO yunpan_cache_receipt;
REVOKE UPDATE,DELETE ON cache_projection_receipts FROM yunpan_cache_receipt;
