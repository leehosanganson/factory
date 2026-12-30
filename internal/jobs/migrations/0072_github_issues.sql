ALTER TABLE factory_threads ADD COLUMN github_key TEXT;
ALTER TABLE factory_threads ADD COLUMN github_issue TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN github_reviewed TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN github_checked BIGINT NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX factory_github_ticket ON factory_threads(repository, github_key) WHERE github_key IS NOT NULL;
CREATE INDEX factory_github_due ON factory_threads(github_checked) WHERE github_key IS NOT NULL;
