-- What became of the files that a run handed in, one row for each file. The rows are there before anything is made, so
-- a request that is sent again makes nothing twice. result is empty until the file is decided.
CREATE TABLE factory_rest_hand_ins (
    job_id text NOT NULL REFERENCES factory_jobs(id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    -- The notebook a note goes to, once it is chosen.
    notebook text NOT NULL DEFAULT '',
    result text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (job_id, position)
);
