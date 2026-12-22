CREATE TABLE factory_live_page_comments (
    notebook TEXT NOT NULL CHECK (notebook <> ''),
    page TEXT NOT NULL CHECK (page <> ''),
    id TEXT NOT NULL CHECK (id <> ''),
    comment TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (notebook, page, id)
);
