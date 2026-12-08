BEGIN;

CREATE TABLE task_chains (
    id uuid PRIMARY KEY,
    domain text NOT NULL CHECK (domain IN ('core', 'ai')),
    version integer NOT NULL,
    input_digest text NOT NULL,
    deadline timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE task_chain_sources (
    chain_id uuid NOT NULL REFERENCES task_chains(id),
    event_id uuid NOT NULL REFERENCES event_inbox(id),
    PRIMARY KEY (chain_id, event_id)
);

ALTER TABLE tasks ADD COLUMN chain_id uuid REFERENCES task_chains(id);
ALTER TABLE tasks DROP CONSTRAINT tasks_state_check;
ALTER TABLE tasks ADD CONSTRAINT tasks_state_check
    CHECK (state IN ('waiting', 'pending', 'running', 'done', 'stopped'));
ALTER TABLE tasks ADD CONSTRAINT tasks_waiting_chain_check
    CHECK (state <> 'waiting' OR (chain_id IS NOT NULL AND attempts = 0 AND dispatches = 0));
ALTER TABLE tasks ADD CONSTRAINT tasks_chain_id_task_id_key UNIQUE (chain_id, id);
CREATE INDEX tasks_waiting_deadline ON tasks(deadline, chain_id, id) WHERE state = 'waiting';

CREATE TABLE task_dependencies (
    chain_id uuid NOT NULL REFERENCES task_chains(id),
    task_id uuid NOT NULL,
    predecessor_id uuid NOT NULL,
    PRIMARY KEY (chain_id, task_id, predecessor_id),
    FOREIGN KEY (chain_id, task_id) REFERENCES tasks(chain_id, id),
    FOREIGN KEY (chain_id, predecessor_id) REFERENCES tasks(chain_id, id),
    CHECK (task_id <> predecessor_id)
);
CREATE INDEX task_dependencies_successors ON task_dependencies(chain_id, predecessor_id, task_id);

COMMIT;
