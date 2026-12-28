ALTER TABLE factory_jobs ADD COLUMN assignment_steps smallint NOT NULL DEFAULT 0 CHECK (assignment_steps BETWEEN 0 AND 5);
