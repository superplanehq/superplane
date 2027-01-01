ALTER TABLE factories ADD COLUMN IF NOT EXISTS assistant jsonb;
ALTER TABLE factories ADD COLUMN IF NOT EXISTS assistant_canvas_id uuid;
