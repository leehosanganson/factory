CREATE TABLE factory_thread_criteria (
    id TEXT PRIMARY KEY NOT NULL,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    text TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    position BIGINT NOT NULL,
    checked BOOLEAN NOT NULL,
    checked_by TEXT,
    checked_by_kind TEXT CHECK (checked_by_kind IN ('person','agent')),
    checked_at BIGINT,
    revision BIGINT NOT NULL CHECK (revision > 0),
    created_by TEXT NOT NULL,
    created_by_kind TEXT NOT NULL CHECK (created_by_kind IN ('person','agent')),
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    CHECK ((checked_by IS NOT NULL) = checked AND (checked_by_kind IS NOT NULL) = checked AND (checked_at IS NOT NULL) = checked)
);
CREATE INDEX factory_thread_criteria_order ON factory_thread_criteria(thread_id, position);
CREATE TRIGGER factory_board_criteria_insert AFTER INSERT ON factory_thread_criteria BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;
CREATE TRIGGER factory_board_criteria_update AFTER UPDATE ON factory_thread_criteria BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;
CREATE TRIGGER factory_board_criteria_delete AFTER DELETE ON factory_thread_criteria BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = OLD.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = OLD.thread_id;
END;
