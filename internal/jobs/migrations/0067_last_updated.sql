-- The last change of a ticket's fields and of a run's status, in UTC microseconds. Zero or NULL means none since this
-- migration, and the older times decide; see threadChange. changed_by_kind says what changed_by names.
ALTER TABLE factory_threads ADD COLUMN changed_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE factory_threads ADD COLUMN changed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN changed_by_kind TEXT NOT NULL DEFAULT '';

-- updated_at of a run also moves with every progress line, so it cannot say when its status changed.
ALTER TABLE factory_jobs ADD COLUMN status_changed_at BIGINT;
CREATE TRIGGER factory_job_status_time AFTER UPDATE OF status ON factory_jobs WHEN OLD.status IS NOT NEW.status BEGIN
    UPDATE factory_jobs SET status_changed_at = max(factory_now_micros(), coalesce(OLD.status_changed_at, 0) + 1) WHERE id = NEW.id;
END;
