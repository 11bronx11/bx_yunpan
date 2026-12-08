BEGIN;

CREATE TABLE async_private_outputs (
    task_id uuid NOT NULL,
    generation bigint NOT NULL,
    bucket text NOT NULL,
    object_key text NOT NULL,
    safe_after timestamptz NOT NULL,
    handled_at timestamptz,
    PRIMARY KEY (task_id, generation)
);
CREATE INDEX async_private_outputs_due ON async_private_outputs(safe_after,task_id,generation)
    WHERE handled_at IS NULL;

COMMIT;
