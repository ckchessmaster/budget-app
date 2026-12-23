-- API latency reduction: expression indexes for the effective-budget-month filters and
-- stored receipt raw-content flags so list/detail reads stop detoasting raw_html/raw_text.

-- 1. Expression index matching COALESCE(budget_month, date_trunc('month', transaction_date::timestamp)::date).
--    transaction_date is DATE; the explicit ::timestamp cast keeps the whole expression
--    IMMUTABLE so PostgreSQL accepts it in an index and query planners can match it.
--    Query sites updated to the identical expression: internal/transaction/repo.go List,
--    internal/budget/summary_service.go, internal/account/solvency.go.
CREATE INDEX IF NOT EXISTS idx_transactions_workspace_effective_month
    ON transactions (
        workspace_id,
        COALESCE(budget_month, date_trunc('month', transaction_date::timestamp)::date),
        transaction_date DESC,
        created_at DESC
    )
    WHERE parent_transaction_id IS NULL;

-- Covering index for category spend aggregation (budget summary & solvency report).
CREATE INDEX IF NOT EXISTS idx_transactions_workspace_effective_month_cat
    ON transactions (
        workspace_id,
        COALESCE(budget_month, date_trunc('month', transaction_date::timestamp)::date),
        category_id
    )
    WHERE category_id IS NOT NULL AND is_transfer = FALSE;

-- 2. Stored boolean flags on receipts so ListReceiptsTx / GetReceiptDetailTx never
--    evaluate BTRIM(raw_html) / BTRIM(raw_text) against (potentially TOASTed) blobs.
--    The generation expressions are immutable; existing rows are backfilled by the
--    ALTER TABLE rewrite. All INSERT sites use explicit column lists, so GENERATED
--    ALWAYS columns are never written directly.
ALTER TABLE receipts
    ADD COLUMN IF NOT EXISTS has_raw_html BOOLEAN
        GENERATED ALWAYS AS (raw_html IS NOT NULL AND BTRIM(raw_html) <> '') STORED,
    ADD COLUMN IF NOT EXISTS has_raw_text BOOLEAN
        GENERATED ALWAYS AS (raw_text IS NOT NULL AND BTRIM(raw_text) <> '') STORED;