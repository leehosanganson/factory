-- A code lets one computer join. Only a keyed hash of it is kept; prefix, its first group, only finds the row.
CREATE TABLE factory_worker_codes (
    id TEXT PRIMARY KEY NOT NULL,
    prefix TEXT NOT NULL UNIQUE,
    code_hash TEXT NOT NULL CHECK (length(code_hash) = 64),
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    expires_at TIMESTAMPTZ NOT NULL,
    wrong INTEGER NOT NULL DEFAULT 0,
    used_at TIMESTAMPTZ,
    worker_id TEXT,
    CHECK ((used_at IS NULL) = (worker_id IS NULL))
);
-- A removed computer keeps its row, so that no other one gets its name.
CREATE TABLE factory_worker_keys (
    worker_id TEXT PRIMARY KEY NOT NULL CHECK (length(worker_id) BETWEEN 1 AND 128),
    key_hash TEXT NOT NULL UNIQUE CHECK (length(key_hash) = 64),
    created_by TEXT NOT NULL,
    joined_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    removed_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX factory_worker_keys_name ON factory_worker_keys(lower(worker_id));
-- Every name, in lower case, that a Worker with the shared secret used for itself, so that no computer that joins gets it.
CREATE TABLE factory_shared_workers (
    name TEXT PRIMARY KEY NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE factory_worker_join_tries (
    scope TEXT PRIMARY KEY NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    wrong INTEGER NOT NULL
);
