ALTER TABLE factory_ticket_task_runs ADD COLUMN answer_id TEXT REFERENCES factory_thread_entries(id) ON DELETE SET NULL;
