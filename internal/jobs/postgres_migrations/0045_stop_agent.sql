-- NULL for ordinary comments; an empty name selects the automatic agent.
ALTER TABLE factory_thread_entries ADD COLUMN stop_agent TEXT;
