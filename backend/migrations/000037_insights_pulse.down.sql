DROP TRIGGER IF EXISTS trg_accounts_sync_balance_snapshot ON accounts;
DROP FUNCTION IF EXISTS sync_account_balance_snapshot();

DROP POLICY IF EXISTS account_balance_snapshots_isolation ON account_balance_snapshots;
DROP TABLE IF EXISTS account_balance_snapshots;

ALTER TABLE categories
    DROP COLUMN IF EXISTS is_essential;
