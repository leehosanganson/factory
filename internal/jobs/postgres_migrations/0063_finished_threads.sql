-- The newest finished tickets, which a run gets as its project's past work.
CREATE INDEX factory_threads_finished_idx ON factory_threads(completed_at DESC, id) WHERE completed_at IS NOT NULL;
