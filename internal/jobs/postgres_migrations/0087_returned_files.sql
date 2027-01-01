ALTER TABLE factory_asset_ids DROP CONSTRAINT factory_asset_ids_kind_check;
ALTER TABLE factory_asset_ids ADD CHECK (kind IN ('ticket','page','picture','schedule','code','file'));

CREATE TABLE factory_returned_files (
    job_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    project TEXT NOT NULL,
    name TEXT NOT NULL,
    size_bytes BIGINT NOT NULL,
    sha256 TEXT NOT NULL,
    parts TEXT NOT NULL DEFAULT '',
    media TEXT NOT NULL DEFAULT '',
    refusal TEXT NOT NULL DEFAULT '',
    changed_us BIGINT NOT NULL,
    deleted INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (job_id, name)
);
CREATE INDEX returned_project ON factory_returned_files(project,name,changed_us);
CREATE INDEX returned_ticket ON factory_returned_files(thread_id,changed_us);
CREATE TABLE factory_retired_parts (object_key TEXT PRIMARY KEY NOT NULL);
