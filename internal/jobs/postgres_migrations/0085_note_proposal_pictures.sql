-- Keep detached keys until the file sweeper has removed their bytes.
CREATE TABLE factory_note_proposal_pictures (
    object_key text PRIMARY KEY,
    job_id text,
    generation bigint,
    upload text NOT NULL,
    name text NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    sha256 text NOT NULL,
    stored boolean NOT NULL DEFAULT false,
    changed_us bigint NOT NULL,
    UNIQUE (job_id, generation, upload),
    FOREIGN KEY (job_id, generation) REFERENCES factory_note_snapshots ON DELETE SET NULL
);
