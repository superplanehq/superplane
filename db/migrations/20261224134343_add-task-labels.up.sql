ALTER TABLE factory_work_orders
    ADD COLUMN labels_revision bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT factory_work_orders_factory_id_id_key UNIQUE (factory_id, id);

CREATE TABLE factory_task_labels (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    factory_id uuid NOT NULL REFERENCES factories(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64),
    normalized_name text NOT NULL,
    UNIQUE (factory_id, normalized_name),
    UNIQUE (factory_id, id)
);

CREATE TABLE factory_work_order_labels (
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    label_id uuid NOT NULL,
    PRIMARY KEY (work_order_id, label_id),
    FOREIGN KEY (factory_id, work_order_id)
        REFERENCES factory_work_orders(factory_id, id) ON DELETE CASCADE,
    FOREIGN KEY (factory_id, label_id)
        REFERENCES factory_task_labels(factory_id, id) ON DELETE CASCADE
);

CREATE INDEX factory_work_order_labels_label_id_work_order_id_idx
    ON factory_work_order_labels (label_id, work_order_id);
