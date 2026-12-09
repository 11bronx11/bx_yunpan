BEGIN;

UPDATE tasks
SET queue='cache',
    dispatch_generation=dispatch_generation+CASE WHEN state='pending' THEN 1 ELSE 0 END,
    dispatch_state=CASE WHEN state='pending' THEN 'pending' ELSE dispatch_state END,
    publish_token=NULL,
    publish_lease_until=NULL,
    publish_confirmed_at=NULL
WHERE queue IN ('core-cache','ai-cache') AND state IN ('pending','running');

ALTER TABLE tasks DROP COLUMN reroute_pending;

COMMIT;
