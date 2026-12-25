-- Where the cards of a canvas stand. home is 'project:' and a project ID, or 'folder:' and the alias of a folder that
-- stands alone. A card is a folder and an item in it, or no item for the folder itself. Without a row it has no place.
CREATE TABLE factory_canvas_places (
    home TEXT NOT NULL CHECK (home <> ''),
    folder TEXT NOT NULL CHECK (folder <> ''),
    item TEXT NOT NULL,
    x INTEGER NOT NULL,
    y INTEGER NOT NULL,
    moved_by TEXT NOT NULL CHECK (moved_by <> ''),
    moved_at_us INTEGER NOT NULL,
    PRIMARY KEY (home, folder, item)
);
