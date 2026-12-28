-- The assets that belong to a ticket. asset_number is the number in factory_asset_ids, so that a renamed asset stays.
-- A row with removed_at was taken off by a person, and a later run does not put it back. Times are in microseconds.
CREATE TABLE factory_thread_assets (
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    asset_number BIGINT NOT NULL CHECK (asset_number > 0),
    origin TEXT NOT NULL CHECK (origin IN ('run','person','tool')),
    added_by TEXT NOT NULL,
    added_by_kind TEXT NOT NULL CHECK (added_by_kind IN ('person','agent')),
    added_by_name TEXT NOT NULL,
    job_id TEXT,
    added_at BIGINT NOT NULL,
    removed_at BIGINT,
    removed_by TEXT,
    PRIMARY KEY (thread_id, asset_number)
);
CREATE INDEX factory_thread_assets_number_idx ON factory_thread_assets(asset_number);
CREATE TRIGGER factory_board_assets_insert AFTER INSERT ON factory_thread_assets BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;
CREATE TRIGGER factory_board_assets_update AFTER UPDATE ON factory_thread_assets BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id = NEW.thread_id;
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id = NEW.thread_id;
END;
