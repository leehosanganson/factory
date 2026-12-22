-- Board fields. priority is empty while unset, labels is a JSON array, and position orders the board:
-- a higher position sorts first. A new Thread takes its creation time in microseconds.
ALTER TABLE factory_threads ADD COLUMN priority TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN labels TEXT NOT NULL DEFAULT '[]';
ALTER TABLE factory_threads ADD COLUMN position INTEGER NOT NULL DEFAULT 0;

-- Existing Threads keep the order they were listed in. Each takes its creation time, or one more than
-- the Thread listed below it when that is higher, so no two share a position.
WITH listed AS (
    SELECT t.id AS id,
        ROW_NUMBER() OVER (ORDER BY COALESCE(t.list_sequence, j.queue_sequence, 0), t.created_at, t.id) AS place,
        COALESCE(CAST(strftime('%s', substr(t.created_at, 1, 19)) AS INTEGER), 0) * 1000000
            + CASE WHEN substr(t.created_at, 20, 1) = '.' THEN CAST(substr(rtrim(substr(t.created_at, 21), 'Z') || '000000', 1, 6) AS INTEGER) ELSE 0 END AS micros
    FROM factory_threads t LEFT JOIN factory_jobs j ON j.id = t.initial_job_id
), placed AS (
    SELECT id, MAX(micros - place) OVER (ORDER BY place ROWS UNBOUNDED PRECEDING) + place AS position FROM listed
)
UPDATE factory_threads SET position = (SELECT placed.position FROM placed WHERE placed.id = factory_threads.id);

CREATE INDEX factory_threads_position_idx ON factory_threads(position);

-- The last change of each Thread, for the board event stream. seq grows with every change, so a reader
-- asks for the Threads changed after the last seq it saw. Triggers keep it for every write path.
CREATE TABLE factory_thread_changes (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    thread_id TEXT NOT NULL UNIQUE REFERENCES factory_threads(id) ON DELETE CASCADE
);

CREATE TRIGGER factory_board_thread_insert AFTER INSERT ON factory_threads BEGIN
    UPDATE factory_threads SET position = MAX(
        COALESCE(CAST(strftime('%s', substr(NEW.created_at, 1, 19)) AS INTEGER), 0) * 1000000
            + CASE WHEN substr(NEW.created_at, 20, 1) = '.' THEN CAST(substr(rtrim(substr(NEW.created_at, 21), 'Z') || '000000', 1, 6) AS INTEGER) ELSE 0 END,
        (SELECT COALESCE(MAX(position), 0) + 1 FROM factory_threads)
    ) WHERE id = NEW.id AND position = 0;
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.id);
END;

CREATE TRIGGER factory_board_thread_update AFTER UPDATE OF owner, due_date, completed_at, agent, priority, labels, position, initial_job_id ON factory_threads
WHEN OLD.owner IS NOT NEW.owner OR OLD.due_date IS NOT NEW.due_date OR OLD.completed_at IS NOT NEW.completed_at OR OLD.agent IS NOT NEW.agent OR OLD.priority IS NOT NEW.priority OR OLD.labels IS NOT NEW.labels OR OLD.position IS NOT NEW.position OR OLD.initial_job_id IS NOT NEW.initial_job_id BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.id);
END;

CREATE TRIGGER factory_board_job_insert AFTER INSERT ON factory_thread_jobs BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.thread_id);
END;

CREATE TRIGGER factory_board_job_update AFTER UPDATE OF status, cancellation_requested ON factory_jobs
WHEN OLD.status IS NOT NEW.status OR OLD.cancellation_requested IS NOT NEW.cancellation_requested BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.id);
END;

CREATE TRIGGER factory_board_reply_insert AFTER INSERT ON factory_agent_replies BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.thread_id);
END;

CREATE TRIGGER factory_board_entry_insert AFTER INSERT ON factory_thread_entries BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.thread_id);
END;

CREATE TRIGGER factory_board_entry_update AFTER UPDATE OF body, delivery, delivered_job_id, omitted_job_id ON factory_thread_entries BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.thread_id);
END;

CREATE TRIGGER factory_board_goal_insert AFTER INSERT ON factory_goal_threads BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.thread_id);
END;

CREATE TRIGGER factory_board_goal_update AFTER UPDATE OF goal_id ON factory_goal_threads WHEN OLD.goal_id IS NOT NEW.goal_id BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (NEW.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (NEW.thread_id);
END;

CREATE TRIGGER factory_board_goal_delete AFTER DELETE ON factory_goal_threads BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (OLD.thread_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (OLD.thread_id);
END;

CREATE TRIGGER factory_board_progress_insert AFTER INSERT ON factory_job_progress BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;

CREATE TRIGGER factory_board_progress_update AFTER UPDATE OF stage, state ON factory_job_progress WHEN OLD.stage IS NOT NEW.stage OR OLD.state IS NOT NEW.state BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;

CREATE TRIGGER factory_board_outcome_insert AFTER INSERT ON factory_job_provider_outcomes BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;

CREATE TRIGGER factory_board_outcome_update AFTER UPDATE OF provider_json ON factory_job_provider_outcomes WHEN OLD.provider_json IS NOT NEW.provider_json BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;

CREATE TRIGGER factory_board_evidence_insert AFTER INSERT ON factory_job_verification_evidence BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;

CREATE TRIGGER factory_board_evidence_update AFTER UPDATE OF evidence_json ON factory_job_verification_evidence WHEN OLD.evidence_json IS NOT NEW.evidence_json BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;
