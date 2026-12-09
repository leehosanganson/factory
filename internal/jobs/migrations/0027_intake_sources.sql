CREATE TABLE factory_intake_sources (
    id TEXT PRIMARY KEY,
    tracker TEXT NOT NULL CHECK (tracker = 'github'),
    source TEXT NOT NULL,
    label TEXT NOT NULL CHECK (label <> ''),
    owner TEXT NOT NULL CHECK (owner <> ''),
    enabled INTEGER NOT NULL CHECK (enabled IN (0,1)),
    created_at TEXT NOT NULL,
    last_checked_at TEXT,
    last_error TEXT NOT NULL DEFAULT '',
    UNIQUE (tracker, source, label)
);
