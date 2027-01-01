-- finished_by and result stay when a task is opened again; state alone says if it is open.
CREATE TABLE factory_ticket_tasks (
    id TEXT PRIMARY KEY NOT NULL,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    position BIGINT NOT NULL,
    text TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    person TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('open','done','skipped')),
    result TEXT NOT NULL CHECK (length(result) <= 2000),
    finished_by TEXT,
    finished_by_kind TEXT CHECK (finished_by_kind IN ('person','agent')),
    finished_at BIGINT,
    revision BIGINT NOT NULL CHECK (revision > 0),
    added_by TEXT NOT NULL,
    added_by_kind TEXT NOT NULL CHECK (added_by_kind IN ('person','agent')),
    added_at BIGINT NOT NULL,
    CHECK (state = 'open' OR finished_by IS NOT NULL),
    CHECK ((finished_by IS NULL) = (finished_by_kind IS NULL) AND (finished_by IS NULL) = (finished_at IS NULL))
);
CREATE INDEX factory_ticket_tasks_order ON factory_ticket_tasks(thread_id, position);
CREATE TABLE factory_ticket_task_waits (
    task_id TEXT NOT NULL REFERENCES factory_ticket_tasks(id) ON DELETE CASCADE,
    waits_for TEXT NOT NULL REFERENCES factory_ticket_tasks(id) ON DELETE CASCADE,
    PRIMARY KEY (task_id, waits_for),
    CHECK (task_id <> waits_for)
);
CREATE INDEX factory_ticket_task_waits_reverse ON factory_ticket_task_waits(waits_for);
CREATE TABLE factory_ticket_task_idempotency (
    principal_id TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    task_id TEXT NOT NULL,
    PRIMARY KEY (principal_id, thread_id, key)
);
CREATE TRIGGER factory_board_tasks AFTER INSERT OR UPDATE OR DELETE ON factory_ticket_tasks FOR EACH ROW EXECUTE FUNCTION factory_board_member_changed();
