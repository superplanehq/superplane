-- Databases on a newer main version can skip the original migration.
ALTER TABLE factory_work_order_artifacts
ADD COLUMN IF NOT EXISTS plan_publication_verified boolean NOT NULL DEFAULT false;
