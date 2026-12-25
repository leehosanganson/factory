-- The events of the calendar. start_at and end_at are days when all_day is set, and clock times in time_zone otherwise.
-- skipped has the days a repeating event leaves out, with commas between them. first_day and last_day are the days it can
-- take place on; last_day is 9999-12-31 when it repeats without an end. project is empty for an event everyone sees.
CREATE TABLE factory_events (
    id TEXT PRIMARY KEY,
    revision INTEGER NOT NULL,
    title TEXT NOT NULL CHECK (title <> ''),
    all_day BOOLEAN NOT NULL,
    start_at TEXT NOT NULL,
    end_at TEXT NOT NULL,
    time_zone TEXT NOT NULL,
    repeats TEXT NOT NULL,
    repeat_until TEXT NOT NULL,
    skipped TEXT NOT NULL,
    project TEXT NOT NULL,
    place TEXT NOT NULL,
    notes TEXT NOT NULL,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    create_key TEXT NOT NULL,
    create_hash TEXT NOT NULL,
    first_day TEXT NOT NULL,
    last_day TEXT NOT NULL
);
CREATE INDEX factory_events_last_day_idx ON factory_events(last_day);
CREATE INDEX factory_events_created_by_idx ON factory_events(created_by);
CREATE UNIQUE INDEX factory_events_create_key_idx ON factory_events(created_by, create_key) WHERE create_key <> '';
