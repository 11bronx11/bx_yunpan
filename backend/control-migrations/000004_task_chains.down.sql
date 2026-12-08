BEGIN;

-- Preserve execution, dependency and receive evidence if the protocol was used.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM task_chains) THEN
        RAISE EXCEPTION 'task chains must be retained after accepting plans';
    END IF;
END;
$$;

DROP TABLE task_dependencies, task_chain_sources;
ALTER TABLE tasks DROP CONSTRAINT tasks_waiting_chain_check, DROP CONSTRAINT tasks_chain_id_task_id_key;
DROP INDEX tasks_waiting_deadline;
ALTER TABLE tasks DROP COLUMN chain_id, DROP CONSTRAINT tasks_state_check;
ALTER TABLE tasks ADD CONSTRAINT tasks_state_check CHECK (state IN ('pending', 'running', 'done', 'stopped'));
DROP TABLE task_chains;

COMMIT;
