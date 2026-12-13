ALTER TABLE factory_threads ADD COLUMN owner text;
ALTER TABLE factory_threads ADD COLUMN owner_changed_by text;
ALTER TABLE factory_threads ADD COLUMN owner_changed_at timestamptz;
