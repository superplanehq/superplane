BEGIN;

CREATE TABLE factory_work_order_relationships (
  source_id uuid NOT NULL REFERENCES factory_work_orders(id) ON DELETE CASCADE,
  target_id uuid NOT NULL REFERENCES factory_work_orders(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('parent', 'blocked_by')),
  PRIMARY KEY (source_id, kind, target_id),
  CHECK (source_id <> target_id)
);

CREATE UNIQUE INDEX factory_work_order_relationships_one_parent
  ON factory_work_order_relationships (source_id) WHERE kind = 'parent';

CREATE INDEX factory_work_order_relationships_target
  ON factory_work_order_relationships (target_id, kind);

CREATE TABLE factory_work_order_subtask_requests (
  parent_order_id uuid NOT NULL REFERENCES factory_work_orders(id) ON DELETE CASCADE,
  request_key text NOT NULL,
  child_order_id uuid NOT NULL REFERENCES factory_work_orders(id) ON DELETE CASCADE,
  PRIMARY KEY (parent_order_id, request_key)
);

CREATE INDEX factory_work_order_subtask_requests_child
  ON factory_work_order_subtask_requests (child_order_id);

COMMIT;
