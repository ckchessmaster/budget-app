DROP INDEX IF EXISTS idx_transactions_pending_bank_feed;

ALTER TABLE transactions
    DROP COLUMN IF EXISTS pending_dropped,
    DROP COLUMN IF EXISTS pending_missing_syncs,
    DROP COLUMN IF EXISTS pending_missing_since;
