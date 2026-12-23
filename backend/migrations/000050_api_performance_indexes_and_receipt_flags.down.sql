ALTER TABLE receipts
    DROP COLUMN IF EXISTS has_raw_text,
    DROP COLUMN IF EXISTS has_raw_html;

DROP INDEX IF EXISTS idx_transactions_workspace_effective_month_cat;
DROP INDEX IF EXISTS idx_transactions_workspace_effective_month;