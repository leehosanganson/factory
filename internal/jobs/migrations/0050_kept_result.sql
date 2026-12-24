-- The run whose kept notebook pages finished this Thread. Empty when a person or an approval finished it.
ALTER TABLE factory_threads ADD COLUMN kept_job_id TEXT NOT NULL DEFAULT '';
