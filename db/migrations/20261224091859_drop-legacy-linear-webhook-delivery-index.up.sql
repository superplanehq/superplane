-- Keep this concurrent operation separate from index creation.
DROP INDEX CONCURRENTLY public.idx_linear_webhook_receipts_delivery;
