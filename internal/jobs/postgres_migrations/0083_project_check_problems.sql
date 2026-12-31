CREATE TABLE factory_project_check_problems (
    worker_id text NOT NULL,
    environment text NOT NULL,
    program text NOT NULL,
    installed text NOT NULL,
    minimum text NOT NULL,
    PRIMARY KEY (worker_id, environment, program)
);
