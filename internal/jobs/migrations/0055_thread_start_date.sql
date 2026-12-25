-- start_date is the calendar day a Thread should start, YYYY-MM-DD, never after due_date. Empty when none is set.
ALTER TABLE factory_threads ADD COLUMN start_date TEXT NOT NULL DEFAULT '';

-- The board trigger names the columns it follows, so it is made again.
DROP TRIGGER factory_board_thread_update;
CREATE TRIGGER factory_board_thread_update AFTER UPDATE OF owner, due_date, start_date, completed_at, agent, priority, labels, position, initial_job_id ON factory_threads
WHEN OLD.owner IS NOT NEW.owner OR OLD.due_date IS NOT NEW.due_date OR OLD.start_date IS NOT NEW.start_date OR OLD.completed_at IS NOT NEW.completed_at OR OLD.agent IS NOT NEW.agent OR OLD.priority IS NOT NEW.priority OR OLD.labels IS NOT NEW.labels OR OLD.position IS NOT NEW.position OR OLD.initial_job_id IS NOT NEW.initial_job_id BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.id);
END;
