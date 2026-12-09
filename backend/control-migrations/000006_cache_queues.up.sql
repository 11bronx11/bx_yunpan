BEGIN;

ALTER TABLE tasks ADD COLUMN reroute_pending boolean NOT NULL DEFAULT false;

-- Application processes stop before migrations. Replace previously issued
-- notices without charging a second dispatch against the original budget.
UPDATE tasks
SET queue=CASE effect_target WHEN 'core' THEN 'core-cache' ELSE 'ai-cache' END,
    dispatch_generation=dispatch_generation+CASE WHEN state='pending' THEN 1 ELSE 0 END,
    reroute_pending=state='pending' AND dispatch_state IN ('publishing','confirmed') AND dispatches>0,
    dispatch_state=CASE WHEN state='pending' THEN 'pending' ELSE dispatch_state END,
    publish_token=NULL,
    publish_lease_until=NULL,
    publish_confirmed_at=NULL
WHERE queue='cache' AND state IN ('pending','running')
  AND ((kind='cache.version.publish' AND effect_target='core')
    OR (kind='cache.ai.version.publish' AND effect_target='ai'));

COMMIT;
