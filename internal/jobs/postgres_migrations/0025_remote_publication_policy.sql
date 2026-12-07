CREATE TABLE factory_rest_remote_publication_policy (
    job_id text NOT NULL,
    generation bigint NOT NULL,
    policy_json text NOT NULL,
    PRIMARY KEY (job_id, generation),
    FOREIGN KEY (job_id, generation) REFERENCES factory_rest_remote_claims(job_id, generation)
);

ALTER TABLE factory_rest_remote_results ADD COLUMN publication_json text NOT NULL DEFAULT '';
