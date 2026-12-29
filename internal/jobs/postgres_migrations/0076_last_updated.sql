-- The last change of a ticket's fields and of a run's status, in UTC microseconds. Zero or NULL means none since this
-- migration, and the older times decide; see threadChange. changed_by_kind says what changed_by names.
ALTER TABLE factory_threads ADD COLUMN changed_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE factory_threads ADD COLUMN changed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN changed_by_kind TEXT NOT NULL DEFAULT '';

-- updated_at of a run also moves with every progress line, so it cannot say when its status changed.
ALTER TABLE factory_jobs ADD COLUMN status_changed_at BIGINT;
CREATE FUNCTION factory_job_status_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.status_changed_at := greatest(floor(extract(epoch FROM clock_timestamp()) * 1000000)::bigint, OLD.status_changed_at + 1);
    RETURN NEW;
END;
$$;
CREATE TRIGGER factory_job_status_time BEFORE UPDATE ON factory_jobs FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION factory_job_status_changed();
