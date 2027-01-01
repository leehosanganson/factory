ALTER TABLE factory_ticket_steps
    DROP CONSTRAINT factory_ticket_steps_round_check,
    ADD CONSTRAINT factory_ticket_steps_round_check CHECK (round BETWEEN 1 AND 6),
    ADD COLUMN new_plan BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN stuck BOOLEAN NOT NULL DEFAULT FALSE;
