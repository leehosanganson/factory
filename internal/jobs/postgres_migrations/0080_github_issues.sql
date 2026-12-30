ALTER TABLE factory_threads ADD COLUMN github_key TEXT;
ALTER TABLE factory_threads ADD COLUMN github_issue TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN github_reviewed TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN github_checked BIGINT NOT NULL DEFAULT 0;
-- The standalone poller cannot read the Controller's dashboard project file.
CREATE TABLE factory_github_connections (alias TEXT PRIMARY KEY, repository TEXT NOT NULL);
-- Earlier adapters could create several tickets. Keep their history and link the oldest.
-- Only signed webhook deliveries use the Controller's fixed source header.
WITH earlier AS (
    SELECT t.id, t.created_at, lower(p.source_repository) || '#' || p.issue_number AS issue_key
    FROM factory_threads t JOIN factory_job_issue_provenance p ON p.job_id=t.initial_job_id
    WHERE p.tracker='github'
    UNION ALL
    SELECT t.id, t.created_at,
           lower(substring(j.request_json::jsonb->>'task' FROM E'\n--- BEGIN UNTRUSTED ISSUE CONTEXT ---\nSource repository: ([A-Za-z0-9-]+/[A-Za-z0-9._-]+)\nIssue number: ')) || '#' || (j.request_json::jsonb->>'issue')
    FROM factory_github_issue_webhook_deliveries d JOIN factory_threads t ON t.id=d.thread_id
    JOIN factory_jobs j ON j.id=t.initial_job_id
), oldest AS (
    SELECT DISTINCT ON (issue_key) id, issue_key FROM earlier WHERE issue_key IS NOT NULL ORDER BY issue_key, created_at, id
)
UPDATE factory_threads t SET github_key=oldest.issue_key FROM oldest WHERE t.id=oldest.id;

CREATE UNIQUE INDEX factory_github_ticket ON factory_threads(github_key) WHERE github_key IS NOT NULL;
CREATE INDEX factory_github_due ON factory_threads(github_checked) WHERE github_key IS NOT NULL;
