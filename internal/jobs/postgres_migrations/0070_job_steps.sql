CREATE TABLE factory_job_steps (
    job_id TEXT PRIMARY KEY NOT NULL REFERENCES factory_jobs(id) ON DELETE CASCADE,
    steps TEXT NOT NULL
);

CREATE TRIGGER factory_board_steps AFTER INSERT OR UPDATE ON factory_job_steps FOR EACH ROW EXECUTE FUNCTION factory_board_job_detail_changed();
