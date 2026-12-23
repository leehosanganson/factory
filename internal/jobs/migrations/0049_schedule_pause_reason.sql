-- Why Factory itself paused a schedule. Empty when a person did.
ALTER TABLE factory_schedules ADD COLUMN pause_reason TEXT NOT NULL DEFAULT '';
