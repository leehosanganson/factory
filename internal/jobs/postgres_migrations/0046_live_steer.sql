ALTER TABLE factory_thread_entries ADD COLUMN live_state TEXT CHECK (live_state IN ('waiting','sending','live','uncertain'));
ALTER TABLE factory_thread_entries ADD COLUMN live_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE factory_thread_entries ADD COLUMN live_batch BIGINT NOT NULL DEFAULT 0;
ALTER TABLE factory_rest_worker_ownership ADD COLUMN live_notes_generation BIGINT NOT NULL DEFAULT 0;
