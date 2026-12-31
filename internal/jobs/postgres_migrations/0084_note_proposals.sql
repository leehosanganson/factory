CREATE TABLE factory_removed_note_copies (
    job_id text NOT NULL REFERENCES factory_thread_jobs(job_id) ON DELETE CASCADE,
    generation bigint NOT NULL,
    PRIMARY KEY (job_id, generation)
);

CREATE TABLE factory_note_snapshots (
    job_id text NOT NULL REFERENCES factory_thread_jobs(job_id) ON DELETE CASCADE,
    generation bigint NOT NULL,
    notebook text NOT NULL REFERENCES factory_notebook_homes(notebook) ON DELETE CASCADE,
    complete boolean NOT NULL DEFAULT false,
    PRIMARY KEY (job_id, generation)
);

CREATE TABLE factory_note_snapshot_pages (
    job_id text NOT NULL,
    generation bigint NOT NULL,
    note_id text NOT NULL,
    version bigint NOT NULL,
    path text NOT NULL,
    PRIMARY KEY (job_id, generation, note_id),
    FOREIGN KEY (job_id, generation) REFERENCES factory_note_snapshots ON DELETE CASCADE,
    FOREIGN KEY (note_id, version) REFERENCES factory_note_versions
);

CREATE TABLE factory_note_snapshot_pictures (
    job_id text NOT NULL,
    generation bigint NOT NULL,
    object_key text NOT NULL REFERENCES factory_note_files ON DELETE CASCADE,
    PRIMARY KEY (job_id, generation, object_key),
    FOREIGN KEY (job_id, generation) REFERENCES factory_note_snapshots ON DELETE CASCADE
);

CREATE TABLE factory_note_proposals (
    job_id text NOT NULL,
    generation bigint NOT NULL,
    note_id text,
    operation text NOT NULL CHECK (operation IN ('create','edit','rename','remove')),
    path text NOT NULL,
    body text,
    UNIQUE (job_id, generation, note_id),
    FOREIGN KEY (job_id, generation) REFERENCES factory_note_snapshots ON DELETE CASCADE,
    FOREIGN KEY (job_id, generation, note_id) REFERENCES factory_note_snapshot_pages ON DELETE CASCADE
);
