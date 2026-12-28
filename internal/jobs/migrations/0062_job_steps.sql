CREATE TABLE factory_job_steps (
    job_id TEXT PRIMARY KEY NOT NULL REFERENCES factory_jobs(id) ON DELETE CASCADE,
    steps TEXT NOT NULL
);

CREATE TRIGGER factory_board_steps_insert AFTER INSERT ON factory_job_steps BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;

CREATE TRIGGER factory_board_steps_update AFTER UPDATE ON factory_job_steps BEGIN
    DELETE FROM factory_thread_changes WHERE thread_id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
    INSERT INTO factory_thread_changes(thread_id) SELECT id FROM factory_threads WHERE id IN (SELECT thread_id FROM factory_thread_jobs WHERE job_id=NEW.job_id UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=NEW.job_id);
END;
