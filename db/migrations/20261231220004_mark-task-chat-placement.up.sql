ALTER TABLE factory_work_order_line_dispatches
    ADD COLUMN IF NOT EXISTS placement_step_index integer;
