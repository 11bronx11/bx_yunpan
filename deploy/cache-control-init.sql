\set ON_ERROR_STOP on
\getenv core_password CORE_CACHE_CONTROL_PASSWORD
\getenv ai_password AI_CACHE_CONTROL_PASSWORD
SELECT 'CREATE ROLE yunpan_core_cache_control LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_core_cache_control') \gexec
SELECT 'CREATE ROLE yunpan_ai_cache_control LOGIN' WHERE NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='yunpan_ai_cache_control') \gexec
SELECT format('ALTER ROLE yunpan_core_cache_control PASSWORD %L', :'core_password') WHERE :'core_password'<>'' \gexec
SELECT format('ALTER ROLE yunpan_ai_cache_control PASSWORD %L', :'ai_password') WHERE :'ai_password'<>'' \gexec

GRANT USAGE ON SCHEMA public TO yunpan_core_cache_control,yunpan_ai_cache_control;
GRANT SELECT,UPDATE ON tasks TO yunpan_core_cache_control,yunpan_ai_cache_control;
GRANT SELECT(identity),INSERT ON quarantines TO yunpan_core_cache_control,yunpan_ai_cache_control;
GRANT SELECT,INSERT,UPDATE ON module_leases TO yunpan_ai_cache_control;
GRANT SELECT ON relay_positions TO yunpan_ai_cache_control;

ALTER TABLE tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE module_leases ENABLE ROW LEVEL SECURITY;
ALTER TABLE relay_positions ENABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tasks_other_roles ON tasks;
CREATE POLICY tasks_other_roles ON tasks
    USING (current_user NOT IN ('yunpan_core_cache_control','yunpan_ai_cache_control'));
DROP POLICY IF EXISTS tasks_core_cache ON tasks;
CREATE POLICY tasks_core_cache ON tasks TO yunpan_core_cache_control
    USING (queue='core-cache' AND effect_target='core' AND kind='cache.version.publish');
DROP POLICY IF EXISTS tasks_ai_cache ON tasks;
CREATE POLICY tasks_ai_cache ON tasks TO yunpan_ai_cache_control
    USING (queue='ai-cache' AND effect_target='ai' AND kind='cache.ai.version.publish');

DROP POLICY IF EXISTS leases_other_roles ON module_leases;
CREATE POLICY leases_other_roles ON module_leases
    USING (current_user NOT IN ('yunpan_core_cache_control','yunpan_ai_cache_control'));
DROP POLICY IF EXISTS leases_ai_cache ON module_leases;
CREATE POLICY leases_ai_cache ON module_leases TO yunpan_ai_cache_control USING (name='ai-cache-event-retention');

DROP POLICY IF EXISTS positions_other_roles ON relay_positions;
CREATE POLICY positions_other_roles ON relay_positions
    USING (current_user NOT IN ('yunpan_core_cache_control','yunpan_ai_cache_control'));
DROP POLICY IF EXISTS positions_ai_cache ON relay_positions;
CREATE POLICY positions_ai_cache ON relay_positions FOR SELECT TO yunpan_ai_cache_control USING (source='ai-cache-primary');
