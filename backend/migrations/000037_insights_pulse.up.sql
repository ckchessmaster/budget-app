ALTER TABLE categories
    ADD COLUMN IF NOT EXISTS is_essential BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE categories
SET is_essential = TRUE
WHERE LOWER(TRIM(group_name)) = 'essentials'
  AND is_essential = FALSE;

CREATE TABLE IF NOT EXISTS account_balance_snapshots (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    snapshot_month DATE NOT NULL,
    account_type account_type NOT NULL,
    balance NUMERIC(12, 2) NOT NULL,
    captured_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, account_id, snapshot_month)
);

CREATE INDEX IF NOT EXISTS idx_account_balance_snapshots_ws_month
    ON account_balance_snapshots (workspace_id, snapshot_month DESC);

ALTER TABLE account_balance_snapshots ENABLE ROW LEVEL SECURITY;
ALTER TABLE account_balance_snapshots FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS account_balance_snapshots_isolation ON account_balance_snapshots;
CREATE POLICY account_balance_snapshots_isolation ON account_balance_snapshots FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

CREATE OR REPLACE FUNCTION sync_account_balance_snapshot()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO account_balance_snapshots (
        workspace_id,
        account_id,
        snapshot_month,
        account_type,
        balance,
        captured_at
    ) VALUES (
        NEW.workspace_id,
        NEW.id,
        date_trunc('month', NOW() AT TIME ZONE 'UTC')::date,
        NEW.type,
        NEW.current_balance,
        NOW()
    )
    ON CONFLICT (workspace_id, account_id, snapshot_month)
    DO UPDATE SET
        account_type = EXCLUDED.account_type,
        balance = EXCLUDED.balance,
        captured_at = NOW();

    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_accounts_sync_balance_snapshot ON accounts;
CREATE TRIGGER trg_accounts_sync_balance_snapshot
    AFTER INSERT OR UPDATE OF current_balance, type ON accounts
    FOR EACH ROW
    EXECUTE FUNCTION sync_account_balance_snapshot();

INSERT INTO account_balance_snapshots (
    workspace_id,
    account_id,
    snapshot_month,
    account_type,
    balance,
    captured_at
)
SELECT
    workspace_id,
    id,
    date_trunc('month', NOW() AT TIME ZONE 'UTC')::date,
    type,
    current_balance,
    NOW()
FROM accounts
ON CONFLICT (workspace_id, account_id, snapshot_month)
DO UPDATE SET
    account_type = EXCLUDED.account_type,
    balance = EXCLUDED.balance,
    captured_at = NOW();
