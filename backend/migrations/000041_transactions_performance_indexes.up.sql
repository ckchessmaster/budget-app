-- Targeted workspace-scoped indexes on transactions to eliminate O(N^2) scans
-- in to_review, split lookup, budget summary, and insights queries under FORCE RLS.

CREATE INDEX IF NOT EXISTS idx_transactions_workspace_parent
    ON transactions (workspace_id, parent_transaction_id)
    WHERE parent_transaction_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_transactions_workspace_parent_null_date
    ON transactions (workspace_id, transaction_date DESC, created_at DESC)
    WHERE parent_transaction_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_transactions_workspace_account
    ON transactions (workspace_id, account_id)
    WHERE parent_transaction_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_transactions_workspace_category
    ON transactions (workspace_id, category_id)
    WHERE category_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_transactions_workspace_review_active
    ON transactions (workspace_id, transaction_date DESC, created_at DESC)
    WHERE parent_transaction_id IS NULL AND review_ignored = FALSE;
