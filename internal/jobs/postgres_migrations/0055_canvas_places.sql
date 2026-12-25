-- Where the cards of a canvas stand. home is 'project:' and a project ID, or 'folder:' and the alias of a folder that
-- stands alone. A card is a folder and an item in it, or no item for the folder itself. Without a row it has no place.
CREATE TABLE factory_canvas_places (
    home text NOT NULL CHECK (home <> ''),
    folder text NOT NULL CHECK (folder <> ''),
    item text NOT NULL,
    x integer NOT NULL,
    y integer NOT NULL,
    moved_by text NOT NULL CHECK (moved_by <> ''),
    moved_at_us bigint NOT NULL,
    PRIMARY KEY (home, folder, item)
);
