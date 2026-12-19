CREATE TABLE factory_live_pages (
    notebook TEXT NOT NULL CHECK (notebook <> ''),
    page TEXT NOT NULL CHECK (page <> ''),
    rev INTEGER NOT NULL CHECK (rev >= 0),
    state TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (notebook, page)
);

CREATE TABLE factory_live_page_steps (
    notebook TEXT NOT NULL,
    page TEXT NOT NULL,
    rev INTEGER NOT NULL CHECK (rev > 0),
    step TEXT NOT NULL,
    PRIMARY KEY (notebook, page, rev),
    FOREIGN KEY (notebook, page) REFERENCES factory_live_pages(notebook, page) ON DELETE CASCADE
);

CREATE TABLE factory_live_delegations (
    id TEXT PRIMARY KEY,
    notebook TEXT NOT NULL CHECK (notebook <> ''),
    page TEXT NOT NULL CHECK (page <> ''),
    job_id TEXT NOT NULL CHECK (job_id <> ''),
    status TEXT NOT NULL CHECK (status <> ''),
    delegation TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
