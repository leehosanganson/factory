-- Notes kept in the database. SQLite has no such tables: its notebooks stay on a Worker.

-- A notebook without a row is on a Worker. While it is copied here or frozen for the switch, its home is still the Worker.
-- worker_head is the Git commit the copy was made from.
CREATE TABLE factory_notebook_homes (
    notebook text PRIMARY KEY CHECK (notebook <> ''),
    title text NOT NULL,
    home text NOT NULL CHECK (home IN ('worker','database')),
    state text NOT NULL CHECK (state IN ('copying','frozen','ready')),
    worker_head text NOT NULL DEFAULT '',
    changed_us bigint NOT NULL,
    CHECK (home = 'worker' OR state = 'ready')
);

-- A note's text, checksum and time are those of its version. title and type are read from the text at each save.
CREATE TABLE factory_notes (
    id text PRIMARY KEY,
    notebook text NOT NULL REFERENCES factory_notebook_homes(notebook),
    path text NOT NULL,
    title text NOT NULL,
    type text NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    deleted_us bigint
);
CREATE UNIQUE INDEX factory_notes_path ON factory_notes(notebook, path) WHERE deleted_us IS NULL;

-- credits is the encoding of projectsfolder.EncodeContributors. A version that leaves the text as it was, such as a rename,
-- has no body: body_version is the version that holds it.
CREATE TABLE factory_note_versions (
    note_id text NOT NULL REFERENCES factory_notes(id),
    version bigint NOT NULL CHECK (version > 0),
    path text NOT NULL,
    body text,
    body_version bigint NOT NULL,
    sha256 text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('create','save','restore','rename','remove','keep','import')),
    actor text NOT NULL CHECK (actor IN ('you','factory')),
    credits text NOT NULL,
    run_id text NOT NULL,
    summary text NOT NULL,
    restored_from bigint NOT NULL,
    created_us bigint NOT NULL,
    PRIMARY KEY (note_id, version),
    CHECK (body_version <= version AND (body IS NOT NULL) = (body_version = version)),
    FOREIGN KEY (note_id, body_version) REFERENCES factory_note_versions(note_id, version)
);

CREATE TABLE factory_note_files (
    object_key text PRIMARY KEY CHECK (object_key <> ''),
    notebook text NOT NULL REFERENCES factory_notebook_homes(notebook),
    kind text NOT NULL CHECK (kind IN ('picture','source')),
    name text NOT NULL,
    media_type text NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    sha256 text NOT NULL,
    state text NOT NULL CHECK (state IN ('pending','ready','deleted')),
    created_us bigint NOT NULL,
    changed_us bigint NOT NULL
);
CREATE UNIQUE INDEX factory_note_files_ready ON factory_note_files(notebook, kind, name) WHERE state = 'ready';
CREATE INDEX factory_note_files_cleanup ON factory_note_files(changed_us) WHERE state <> 'ready';

-- The pictures each version shows. A file named here is never removed.
CREATE TABLE factory_note_version_files (
    note_id text NOT NULL,
    version bigint NOT NULL,
    object_key text NOT NULL REFERENCES factory_note_files(object_key),
    PRIMARY KEY (note_id, version, object_key),
    FOREIGN KEY (note_id, version) REFERENCES factory_note_versions(note_id, version)
);
CREATE INDEX factory_note_version_files_key ON factory_note_version_files(object_key);
