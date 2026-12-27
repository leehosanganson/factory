-- The page of an agent shows its tickets. These find the runs of an agent, so that one with few of them does not look at
-- every Thread.
CREATE INDEX factory_jobs_agent_idx ON factory_jobs((request_json::jsonb->>'agent'));
CREATE INDEX factory_rest_remote_claims_agent_idx ON factory_rest_remote_claims((harness_json::jsonb->>'agent'));
