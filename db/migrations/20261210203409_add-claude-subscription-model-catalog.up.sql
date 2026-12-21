ALTER TABLE factory_claude_connections
  ADD COLUMN catalog_task_id uuid,
  ADD COLUMN catalog_loaded_at timestamptz;
