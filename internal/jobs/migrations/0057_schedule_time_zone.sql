-- The cron of a schedule is read on the clock of this time zone. Older schedules stay on UTC.
ALTER TABLE factory_schedules ADD COLUMN time_zone TEXT NOT NULL DEFAULT 'UTC';
