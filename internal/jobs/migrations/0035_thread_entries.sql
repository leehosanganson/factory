CREATE TABLE factory_thread_entries (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    id TEXT NOT NULL UNIQUE,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind = 'comment'),
    author_kind TEXT NOT NULL CHECK (author_kind IN ('person','agent')),
    author TEXT NOT NULL,
    body TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 4000),
    mentions TEXT NOT NULL DEFAULT '[]',
    job_id TEXT,
    delivery TEXT NOT NULL DEFAULT 'none' CHECK (delivery IN ('none','pending','delivered','next_run')),
    created_at TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    UNIQUE (author, thread_id, idempotency_key)
);
CREATE INDEX factory_thread_entries_thread_idx ON factory_thread_entries(thread_id, seq);
