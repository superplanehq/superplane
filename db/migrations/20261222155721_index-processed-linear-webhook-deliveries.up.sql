BEGIN;

DROP INDEX idx_linear_webhook_receipts_delivery;
CREATE INDEX idx_linear_webhook_receipts_delivery
  ON linear_webhook_receipts (webhook_id, delivery_key)
  WHERE delivery_key <> '' AND outcome IN ('accepted', 'ignored');

COMMIT;
