-- Files, live journals and proposals can be purged. Their absence cannot prove
-- that nothing changed since the switch. Only the switch sets this flag.
ALTER TABLE factory_notebook_homes ADD COLUMN import_undoable boolean NOT NULL DEFAULT false;
