-- No backfill: an already reviewed result must not start waiting.
ALTER TABLE factory_ticket_steps ADD COLUMN github_checks jsonb;

-- Keep claims off the Board change stream. A step is unique to one Check.
CREATE TABLE factory_github_check_waits (
    job_id text PRIMARY KEY REFERENCES factory_ticket_steps(job_id) ON DELETE CASCADE,
    due timestamptz NOT NULL DEFAULT now(),
    failures integer NOT NULL DEFAULT 0
);
CREATE INDEX factory_github_check_due ON factory_github_check_waits(due);
