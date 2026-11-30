ALTER TABLE transactions
    ADD COLUMN IF NOT EXISTS pending_missing_since TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS pending_missing_syncs INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS pending_dropped BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_transactions_pending_bank_feed
    ON transactions (workspace_id, account_id)
    WHERE status = 'PENDING' AND origin = 'BANK_FEED' AND parent_transaction_id IS NULL;
