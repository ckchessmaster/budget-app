-- Reverts the schema added by 000053. The status transitions performed by its
-- one-time data backfill are intentionally not reversible: the original
-- UNMATCHED vs ORPHANED state of each parked row is not stored anywhere, so this
-- migration can only drop the companion link, not resurrect the old statuses.

DROP INDEX IF EXISTS idx_receipts_ws_order_id;
DROP INDEX IF EXISTS idx_receipts_duplicate_of;

ALTER TABLE receipts DROP CONSTRAINT IF EXISTS receipts_duplicate_of_not_self;
ALTER TABLE receipts DROP COLUMN IF EXISTS duplicate_of_receipt_id;