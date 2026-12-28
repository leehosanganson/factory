ALTER TABLE factory_deliveries ADD COLUMN secret_check jsonb;
ALTER TABLE factory_deliveries ADD COLUMN allowed boolean NOT NULL DEFAULT false;
