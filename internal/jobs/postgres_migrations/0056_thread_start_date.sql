-- start_date is the calendar day a Thread should start, YYYY-MM-DD, never after due_date. Empty when none is set.
ALTER TABLE factory_threads ADD COLUMN start_date text NOT NULL DEFAULT '';

-- The board trigger names the columns it follows, so it is made again.
DROP TRIGGER factory_board_thread_update ON factory_threads;
CREATE TRIGGER factory_board_thread_update AFTER UPDATE ON factory_threads FOR EACH ROW WHEN (OLD.owner IS DISTINCT FROM NEW.owner OR OLD.due_date IS DISTINCT FROM NEW.due_date OR OLD.start_date IS DISTINCT FROM NEW.start_date OR OLD.completed_at IS DISTINCT FROM NEW.completed_at OR OLD.agent IS DISTINCT FROM NEW.agent OR OLD.priority IS DISTINCT FROM NEW.priority OR OLD.labels IS DISTINCT FROM NEW.labels OR OLD.position IS DISTINCT FROM NEW.position OR OLD.initial_job_id IS DISTINCT FROM NEW.initial_job_id) EXECUTE FUNCTION factory_board_thread_changed();
