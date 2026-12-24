-- picture names one of the pictures Factory draws. Empty means none. The server knows the list, not the database, so
-- a new picture needs no migration.
ALTER TABLE factory_project_groups ADD COLUMN picture TEXT NOT NULL DEFAULT '';
