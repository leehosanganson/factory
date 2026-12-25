-- The events of the calendar. start_at and end_at are days when all_day is set, and clock times in time_zone otherwise.
-- skipped has the days a repeating event leaves out, with commas between them. first_day and last_day are the days it can
-- take place on; last_day is 9999-12-31 when it repeats without an end. project is empty for an event everyone sees.
CREATE TABLE factory_events (
    id text PRIMARY KEY,
    revision bigint NOT NULL,
    title text NOT NULL CHECK (title <> ''),
    all_day boolean NOT NULL,
    start_at text NOT NULL,
    end_at text NOT NULL,
    time_zone text NOT NULL,
    repeats text NOT NULL,
    repeat_until text NOT NULL,
    skipped text NOT NULL,
    project text NOT NULL,
    place text NOT NULL,
    notes text NOT NULL,
    created_by text NOT NULL CHECK (created_by <> ''),
    create_key text NOT NULL,
    create_hash text NOT NULL,
    first_day text NOT NULL,
    last_day text NOT NULL
);
CREATE INDEX factory_events_last_day_idx ON factory_events(last_day);
CREATE INDEX factory_events_created_by_idx ON factory_events(created_by);
CREATE UNIQUE INDEX factory_events_create_key_idx ON factory_events(created_by, create_key) WHERE create_key <> '';
