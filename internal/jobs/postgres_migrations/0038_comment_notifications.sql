ALTER TABLE factory_thread_notifications
    DROP CONSTRAINT factory_thread_notifications_status_check,
    ALTER COLUMN done_cycle DROP NOT NULL,
    ADD COLUMN count bigint NOT NULL DEFAULT 0,
    ADD COLUMN first_id bigint NOT NULL DEFAULT 0,
    ADD CHECK (status IN ('done', 'needs_answer', 'comment')),
    ADD CHECK ((status = 'comment' AND count > 0 AND done_cycle IS NULL) OR (status <> 'comment' AND count = 0 AND done_cycle IS NOT NULL));
