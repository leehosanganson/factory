CREATE TABLE factory_thread_blockers (
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    blocker_thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    relation_id TEXT NOT NULL UNIQUE,
    added_by TEXT NOT NULL,
    added_at BIGINT NOT NULL,
    PRIMARY KEY (thread_id, blocker_thread_id),
    CHECK (thread_id <> blocker_thread_id)
);
CREATE INDEX factory_blocked_threads ON factory_thread_blockers(blocker_thread_id, thread_id);

CREATE TABLE factory_thread_pending_start (
    thread_id TEXT PRIMARY KEY REFERENCES factory_threads(id) ON DELETE CASCADE,
    agent TEXT NOT NULL,
    requested_by TEXT NOT NULL,
    requested_at BIGINT NOT NULL,
    assignment_id TEXT NOT NULL UNIQUE,
    state TEXT NOT NULL CHECK (state IN ('waiting', 'ready', 'needs_attention')),
    reason TEXT CHECK (reason IN ('needs_assignment', 'cannot_start'))
);
CREATE INDEX factory_pending_state ON factory_thread_pending_start(state, requested_at);

-- Keep the discussion history separate from comments delivered to agents.
CREATE TABLE factory_thread_blocker_events (
    id TEXT PRIMARY KEY,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    created_at BIGINT NOT NULL
);
CREATE INDEX factory_blocker_history ON factory_thread_blocker_events(thread_id, created_at);

-- Also enforce the hold for an older Controller during a rolling upgrade.
CREATE TRIGGER factory_guard_blocked_start BEFORE UPDATE OF started_at, completed_at, initial_job_id ON factory_threads
WHEN ((OLD.started_at IS NULL AND NEW.started_at IS NOT NULL) OR (OLD.completed_at IS NULL AND NEW.completed_at IS NOT NULL) OR (OLD.initial_job_id IS NULL AND NEW.initial_job_id IS NOT NULL))
AND EXISTS (SELECT 1 FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE b.thread_id=NEW.id AND t.completed_at IS NULL) BEGIN
    SELECT RAISE(ABORT, 'ticket is blocked');
END;

CREATE TRIGGER factory_board_blockers_insert AFTER INSERT ON factory_thread_blockers BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;

CREATE TRIGGER factory_board_blockers_delete AFTER DELETE ON factory_thread_blockers BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = OLD.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = OLD.thread_id;
END;

CREATE TRIGGER factory_board_pending_insert AFTER INSERT ON factory_thread_pending_start BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;

CREATE TRIGGER factory_board_pending_update AFTER UPDATE ON factory_thread_pending_start BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;

CREATE TRIGGER factory_board_pending_delete AFTER DELETE ON factory_thread_pending_start BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = OLD.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = OLD.thread_id;
END;
