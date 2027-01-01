-- A reply has a job and a ticket but no row in factory_thread_jobs.
-- Deleting either the job or the ticket must still remove its copies.
ALTER TABLE factory_note_snapshots DROP CONSTRAINT factory_note_snapshots_job_id_fkey,
    ADD FOREIGN KEY (job_id) REFERENCES factory_jobs(id) ON DELETE CASCADE,
    ADD COLUMN thread_id text REFERENCES factory_threads(id) ON DELETE CASCADE;
UPDATE factory_note_snapshots s SET thread_id=m.thread_id FROM factory_thread_jobs m WHERE m.job_id=s.job_id;
ALTER TABLE factory_note_snapshots ALTER COLUMN thread_id SET NOT NULL;

ALTER TABLE factory_removed_note_copies DROP CONSTRAINT factory_removed_note_copies_job_id_fkey,
    ADD FOREIGN KEY (job_id) REFERENCES factory_jobs(id) ON DELETE CASCADE,
    ADD COLUMN thread_id text REFERENCES factory_threads(id) ON DELETE CASCADE;
UPDATE factory_removed_note_copies c SET thread_id=m.thread_id FROM factory_thread_jobs m WHERE m.job_id=c.job_id;
ALTER TABLE factory_removed_note_copies ALTER COLUMN thread_id SET NOT NULL;
