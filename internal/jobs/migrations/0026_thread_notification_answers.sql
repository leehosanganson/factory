CREATE TABLE factory_thread_notifications_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    done_cycle INTEGER NOT NULL,
    owner TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('done', 'needs_answer')),
    created_at TEXT NOT NULL,
    UNIQUE(thread_id, done_cycle)
);
INSERT INTO factory_thread_notifications_new(id, thread_id, done_cycle, owner, status, created_at)
    SELECT id, thread_id, done_cycle, owner, status, created_at FROM factory_thread_notifications;
DROP TABLE factory_thread_notifications;
ALTER TABLE factory_thread_notifications_new RENAME TO factory_thread_notifications;
CREATE INDEX factory_thread_notifications_owner_id ON factory_thread_notifications(owner, id DESC);
