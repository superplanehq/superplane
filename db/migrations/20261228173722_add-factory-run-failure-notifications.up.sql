CREATE TABLE factory_run_failure_notifications (
  run_id UUID NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  work_order_id UUID NOT NULL REFERENCES factory_work_orders(id) ON DELETE CASCADE,
  organization_id UUID NOT NULL,
  factory_id UUID NOT NULL,
  automation_name TEXT NOT NULL,
  next_attempt_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (run_id, work_order_id)
);

CREATE INDEX idx_factory_run_failure_notifications_due
  ON factory_run_failure_notifications (next_attempt_at, run_id, work_order_id);

CREATE INDEX idx_factory_run_failure_notifications_work_order
  ON factory_run_failure_notifications (work_order_id);
