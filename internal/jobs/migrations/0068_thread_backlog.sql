ALTER TABLE factory_threads ADD COLUMN backlog BOOLEAN NOT NULL DEFAULT FALSE CHECK (NOT backlog OR (started_at IS NULL AND completed_at IS NULL AND initial_job_id IS NULL));

DROP TRIGGER factory_board_thread_update;
CREATE TRIGGER factory_board_thread_update AFTER UPDATE OF backlog, started_at, owner, due_date, start_date, completed_at, agent, priority, labels, position, initial_job_id ON factory_threads
WHEN OLD.backlog IS NOT NEW.backlog OR OLD.started_at IS NOT NEW.started_at OR OLD.owner IS NOT NEW.owner OR OLD.due_date IS NOT NEW.due_date OR OLD.start_date IS NOT NEW.start_date OR OLD.completed_at IS NOT NEW.completed_at OR OLD.agent IS NOT NEW.agent OR OLD.priority IS NOT NEW.priority OR OLD.labels IS NOT NEW.labels OR OLD.position IS NOT NEW.position OR OLD.initial_job_id IS NOT NEW.initial_job_id BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.id);
END;
