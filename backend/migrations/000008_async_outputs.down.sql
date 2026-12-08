BEGIN;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM async_private_outputs) THEN
        RAISE EXCEPTION 'retain private output evidence before changing protocol';
    END IF;
END;
$$;

DROP TABLE async_private_outputs;

COMMIT;
