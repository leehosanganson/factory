CREATE TABLE factory_intake_sources (
    id text PRIMARY KEY,
    tracker text NOT NULL CHECK (tracker = 'github'),
    source text NOT NULL,
    label text NOT NULL CHECK (label <> ''),
    owner text NOT NULL CHECK (owner <> ''),
    enabled boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    last_checked_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    UNIQUE (tracker, source, label)
);
