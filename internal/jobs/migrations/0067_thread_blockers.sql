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

-- Keep the discussion history separate from comments delivered to agents. blocker_thread_id lets a reader learn only
-- once about blockers they may not open. It has no reference, because the entry stays when that ticket is deleted.
CREATE TABLE factory_thread_blocker_events (
    id TEXT PRIMARY KEY,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    blocker_thread_id TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL
);
CREATE INDEX factory_blocker_history ON factory_thread_blocker_events(thread_id, created_at);

-- These rules live here so that they also hold for an older Controller during a rolling upgrade.
-- Work starts only when nothing blocks it. It then uses up the waiting start and drops the links, so a blocker that is
-- opened again later does not hold work that has begun.
CREATE TRIGGER factory_guard_blocked_start BEFORE UPDATE OF started_at, completed_at, initial_job_id ON factory_threads
WHEN (OLD.started_at IS NULL AND NEW.started_at IS NOT NULL) OR (OLD.completed_at IS NULL AND NEW.completed_at IS NOT NULL) OR (OLD.initial_job_id IS NULL AND NEW.initial_job_id IS NOT NULL) BEGIN
    SELECT RAISE(ABORT, 'ticket is blocked') WHERE EXISTS (SELECT 1 FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE b.thread_id=NEW.id AND t.completed_at IS NULL);
    DELETE FROM factory_thread_pending_start WHERE thread_id=NEW.id;
    DELETE FROM factory_thread_blockers WHERE thread_id=NEW.id;
END;

-- Another owner or agent ends a waiting start. This version saves the new waiting start after the agent.
-- Reassigning the same agent with an older Controller sharing this SQLite file is not supported.
CREATE TRIGGER factory_cancel_waiting_start AFTER UPDATE OF owner, agent ON factory_threads
WHEN COALESCE(OLD.owner,'') <> COALESCE(NEW.owner,'') OR OLD.agent <> NEW.agent BEGIN
    DELETE FROM factory_thread_pending_start WHERE thread_id=NEW.id;
END;

-- Tell the Board about waiting tickets when a blocker finishes or opens again. Opening it holds a ready start again.
CREATE TRIGGER factory_blocker_completion AFTER UPDATE OF completed_at ON factory_threads
WHEN (OLD.completed_at IS NULL) <> (NEW.completed_at IS NULL) BEGIN
    UPDATE factory_thread_pending_start SET state='waiting' WHERE NEW.completed_at IS NULL AND state='ready' AND thread_id IN (SELECT thread_id FROM factory_thread_blockers WHERE blocker_thread_id=NEW.id);
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_blockers WHERE blocker_thread_id=NEW.id);
    INSERT INTO factory_thread_changes(thread_id) SELECT thread_id FROM factory_thread_blockers WHERE blocker_thread_id=NEW.id;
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
