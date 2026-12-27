CREATE TABLE factory_asset_ids (
    number BIGINT PRIMARY KEY NOT NULL CHECK (number > 0),
    kind TEXT NOT NULL CHECK (kind IN ('ticket','page','picture','schedule','code')),
    ref TEXT NOT NULL,
    created_us BIGINT NOT NULL,
    UNIQUE (kind, ref)
);
