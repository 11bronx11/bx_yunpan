BEGIN;

INSERT INTO task_chains(id,domain,version,input_digest,deadline,created_at)
SELECT md5('bx/async/chain/v1:'||semantic_key)::uuid,
       CASE WHEN effect_target='ai' THEN 'ai' ELSE 'core' END,
       1,input_digest,deadline,created_at
FROM tasks WHERE chain_id IS NULL;

UPDATE tasks SET chain_id=md5('bx/async/chain/v1:'||semantic_key)::uuid
WHERE chain_id IS NULL;

INSERT INTO task_chain_sources(chain_id,event_id)
SELECT DISTINCT t.chain_id,e.id
FROM tasks t JOIN task_sources s ON s.task_id=t.id
JOIN event_inbox e ON s.source_key='event:'||e.id::text
ON CONFLICT DO NOTHING;

ALTER TABLE tasks ALTER COLUMN chain_id SET NOT NULL;

COMMIT;
