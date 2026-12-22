CREATE TABLE factory_dashboard_sessions (
    token_hash TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    role TEXT NOT NULL,
    username TEXT NOT NULL,
    credential TEXT NOT NULL,
    expires_at_ms INTEGER NOT NULL
);
CREATE INDEX factory_dashboard_sessions_username ON factory_dashboard_sessions(username);
CREATE INDEX factory_dashboard_sessions_expiry ON factory_dashboard_sessions(expires_at_ms);
