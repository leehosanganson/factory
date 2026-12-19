CREATE TABLE factory_live_pages (
    notebook text NOT NULL CHECK (notebook <> ''),
    page text NOT NULL CHECK (page <> ''),
    rev integer NOT NULL CHECK (rev >= 0),
    state text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (notebook, page)
);

CREATE TABLE factory_live_page_steps (
    notebook text NOT NULL,
    page text NOT NULL,
    rev integer NOT NULL CHECK (rev > 0),
    step text NOT NULL,
    PRIMARY KEY (notebook, page, rev),
    FOREIGN KEY (notebook, page) REFERENCES factory_live_pages(notebook, page) ON DELETE CASCADE
);

CREATE TABLE factory_live_delegations (
    id text PRIMARY KEY,
    notebook text NOT NULL CHECK (notebook <> ''),
    page text NOT NULL CHECK (page <> ''),
    job_id text NOT NULL CHECK (job_id <> ''),
    status text NOT NULL CHECK (status <> ''),
    delegation text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
