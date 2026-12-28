CREATE TABLE factory_deliveries (
    job_id text PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    worker_id text NOT NULL,
    boot_id text,
    owner_hash bytea,
    generation bigint NOT NULL,
    commit_id text NOT NULL,
    description text NOT NULL,
    state text NOT NULL DEFAULT 'initial',
    tries integer NOT NULL DEFAULT 1,
    version bigint NOT NULL DEFAULT 0,
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX factory_initial_deliveries ON factory_deliveries(job_id) WHERE state='initial';
CREATE INDEX factory_delivery_queue ON factory_deliveries(worker_id, changed_at) WHERE state IN ('send','check');
