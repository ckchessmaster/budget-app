DROP TABLE IF EXISTS simplefin_ignored_accounts;
DROP TABLE IF EXISTS simplefin_account_links;
DROP INDEX IF EXISTS idx_accounts_workspace_simplefin_org_key;
ALTER TABLE accounts
    DROP COLUMN IF EXISTS simplefin_balance_only,
    DROP COLUMN IF EXISTS simplefin_org_key;
-- PostgreSQL cannot drop a single value from an enum without recreating the type.
-- Keep rollback as a safe no-op for account_type 'crypto'.
SELECT 1;
