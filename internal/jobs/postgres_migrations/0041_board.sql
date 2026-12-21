-- Board fields. priority is empty while unset, labels is a JSON array, and position orders the board:
-- a higher position sorts first. A new Thread takes its creation time in microseconds.
ALTER TABLE factory_threads ADD COLUMN priority text NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN labels text NOT NULL DEFAULT '[]';
ALTER TABLE factory_threads ADD COLUMN position bigint NOT NULL DEFAULT 0;

-- Existing Threads keep the order they were listed in. Each takes its creation time, or one more than
-- the Thread listed below it when that is higher, so no two share a position.
WITH listed AS (
    SELECT t.id,
        ROW_NUMBER() OVER (ORDER BY COALESCE(t.list_sequence, j.queue_sequence, 0), t.created_at, t.id) AS place,
        floor(extract(epoch FROM t.created_at) * 1000000)::bigint AS micros
    FROM factory_threads t LEFT JOIN factory_jobs j ON j.id = t.initial_job_id
), placed AS (
    SELECT id, MAX(micros - place) OVER (ORDER BY place ROWS UNBOUNDED PRECEDING) + place AS position FROM listed
)
UPDATE factory_threads SET position = placed.position FROM placed WHERE placed.id = factory_threads.id;

CREATE INDEX factory_threads_position_idx ON factory_threads(position);

-- Threads are inserted under the admission lock, so two new Threads never take the same position.
CREATE FUNCTION factory_board_place_thread() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.position = 0 THEN
        NEW.position := GREATEST(floor(extract(epoch FROM NEW.created_at) * 1000000)::bigint, (SELECT COALESCE(MAX(position), 0) + 1 FROM factory_threads));
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER factory_board_thread_place BEFORE INSERT ON factory_threads FOR EACH ROW EXECUTE FUNCTION factory_board_place_thread();

-- Every change to a Thread sends its id on one channel when the transaction commits, for the board
-- event stream of each API process. A notification holds the id only and is not stored.
CREATE FUNCTION factory_board_thread_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('factory_thread_changes', NEW.id);
    RETURN NULL;
END;
$$;
CREATE FUNCTION factory_board_member_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('factory_thread_changes', CASE WHEN TG_OP = 'DELETE' THEN OLD.thread_id ELSE NEW.thread_id END);
    RETURN NULL;
END;
$$;
CREATE FUNCTION factory_board_job_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('factory_thread_changes', m.thread_id) FROM (
        SELECT thread_id FROM factory_thread_jobs WHERE job_id = NEW.id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id = NEW.id
    ) m;
    RETURN NULL;
END;
$$;
CREATE FUNCTION factory_board_job_detail_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('factory_thread_changes', m.thread_id) FROM (
        SELECT thread_id FROM factory_thread_jobs WHERE job_id = NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id = NEW.job_id
    ) m;
    RETURN NULL;
END;
$$;

CREATE TRIGGER factory_board_thread_insert AFTER INSERT ON factory_threads FOR EACH ROW EXECUTE FUNCTION factory_board_thread_changed();
CREATE TRIGGER factory_board_thread_update AFTER UPDATE ON factory_threads FOR EACH ROW WHEN (OLD.owner IS DISTINCT FROM NEW.owner OR OLD.due_date IS DISTINCT FROM NEW.due_date OR OLD.completed_at IS DISTINCT FROM NEW.completed_at OR OLD.agent IS DISTINCT FROM NEW.agent OR OLD.priority IS DISTINCT FROM NEW.priority OR OLD.labels IS DISTINCT FROM NEW.labels OR OLD.position IS DISTINCT FROM NEW.position OR OLD.initial_job_id IS DISTINCT FROM NEW.initial_job_id) EXECUTE FUNCTION factory_board_thread_changed();
CREATE TRIGGER factory_board_job_insert AFTER INSERT ON factory_thread_jobs FOR EACH ROW EXECUTE FUNCTION factory_board_member_changed();
CREATE TRIGGER factory_board_job_update AFTER UPDATE ON factory_jobs FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status OR OLD.cancellation_requested IS DISTINCT FROM NEW.cancellation_requested) EXECUTE FUNCTION factory_board_job_changed();
CREATE TRIGGER factory_board_reply_insert AFTER INSERT ON factory_agent_replies FOR EACH ROW EXECUTE FUNCTION factory_board_member_changed();
CREATE TRIGGER factory_board_entry_insert AFTER INSERT ON factory_thread_entries FOR EACH ROW EXECUTE FUNCTION factory_board_member_changed();
CREATE TRIGGER factory_board_entry_update AFTER UPDATE ON factory_thread_entries FOR EACH ROW EXECUTE FUNCTION factory_board_member_changed();
CREATE TRIGGER factory_board_goal_insert AFTER INSERT OR DELETE ON factory_goal_threads FOR EACH ROW EXECUTE FUNCTION factory_board_member_changed();
CREATE TRIGGER factory_board_goal_update AFTER UPDATE ON factory_goal_threads FOR EACH ROW WHEN (OLD.goal_id IS DISTINCT FROM NEW.goal_id) EXECUTE FUNCTION factory_board_member_changed();
CREATE TRIGGER factory_board_progress_insert AFTER INSERT ON factory_job_progress FOR EACH ROW EXECUTE FUNCTION factory_board_job_detail_changed();
CREATE TRIGGER factory_board_progress_update AFTER UPDATE ON factory_job_progress FOR EACH ROW WHEN (OLD.stage IS DISTINCT FROM NEW.stage OR OLD.state IS DISTINCT FROM NEW.state) EXECUTE FUNCTION factory_board_job_detail_changed();
CREATE TRIGGER factory_board_outcome_insert AFTER INSERT ON factory_job_provider_outcomes FOR EACH ROW EXECUTE FUNCTION factory_board_job_detail_changed();
CREATE TRIGGER factory_board_outcome_update AFTER UPDATE ON factory_job_provider_outcomes FOR EACH ROW WHEN (OLD.provider_json IS DISTINCT FROM NEW.provider_json) EXECUTE FUNCTION factory_board_job_detail_changed();
CREATE TRIGGER factory_board_evidence_insert AFTER INSERT ON factory_job_verification_evidence FOR EACH ROW EXECUTE FUNCTION factory_board_job_detail_changed();
CREATE TRIGGER factory_board_evidence_update AFTER UPDATE ON factory_job_verification_evidence FOR EACH ROW WHEN (OLD.evidence_json IS DISTINCT FROM NEW.evidence_json) EXECUTE FUNCTION factory_board_job_detail_changed();
