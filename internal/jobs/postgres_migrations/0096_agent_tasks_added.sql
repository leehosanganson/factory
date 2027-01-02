ALTER TABLE factory_threads ADD COLUMN agent_tasks_added BIGINT NOT NULL DEFAULT 0;
UPDATE factory_threads SET agent_tasks_added = (
    SELECT count(*) FROM factory_ticket_tasks WHERE thread_id = factory_threads.id AND added_by_kind = 'agent'
);
