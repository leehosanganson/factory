CREATE TABLE factory_live_page_comments (
    notebook text NOT NULL CHECK (notebook <> ''),
    page text NOT NULL CHECK (page <> ''),
    id text NOT NULL CHECK (id <> ''),
    comment text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (notebook, page, id)
);
