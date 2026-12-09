ALTER TABLE factory_thread_notifications DROP CONSTRAINT factory_thread_notifications_status_check;
ALTER TABLE factory_thread_notifications ADD CONSTRAINT factory_thread_notifications_status_check CHECK (status IN ('done', 'needs_answer'));
