-- Older account sessions cannot distinguish passwords from linked identities.
DELETE FROM factory_dashboard_sessions;
ALTER TABLE factory_dashboard_sessions ADD COLUMN provider TEXT NOT NULL;
ALTER TABLE factory_dashboard_sessions ADD COLUMN created_order BIGINT NOT NULL;
CREATE INDEX factory_dashboard_sessions_owner ON factory_dashboard_sessions(principal_id, created_order);

-- An empty username applies to the whole provider. An empty link blocks sign-in.
CREATE TABLE factory_dashboard_links (
    provider TEXT NOT NULL,
    username TEXT NOT NULL,
    link TEXT NOT NULL,
    PRIMARY KEY (provider, username)
);
