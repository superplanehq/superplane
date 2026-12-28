CREATE INDEX CONCURRENTLY idx_linear_webhook_receipts_processed_delivery
  ON public.linear_webhook_receipts (webhook_id, delivery_key)
  WHERE delivery_key <> '' AND outcome IN ('accepted', 'ignored');
