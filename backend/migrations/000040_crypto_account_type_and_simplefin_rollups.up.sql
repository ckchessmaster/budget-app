-- Crypto account type & SimpleFIN multi-wallet rollups

ALTER TYPE account_type ADD VALUE IF NOT EXISTS 'crypto';

ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS simplefin_org_key TEXT,
    ADD COLUMN IF NOT EXISTS simplefin_balance_only BOOLEAN NOT NULL DEFAULT FALSE;

CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_workspace_simplefin_org_key
    ON accounts (workspace_id, simplefin_org_key)
    WHERE simplefin_org_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS simplefin_account_links (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    budget_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    external_account_id VARCHAR(255) NOT NULL,
    external_name VARCHAR(255) NOT NULL DEFAULT '',
    org_domain TEXT NOT NULL DEFAULT '',
    org_name TEXT NOT NULL DEFAULT '',
    currency VARCHAR(16) NOT NULL DEFAULT 'USD',
    last_balance NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    last_synced_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, external_account_id)
);

CREATE INDEX IF NOT EXISTS idx_simplefin_account_links_budget_account
    ON simplefin_account_links (workspace_id, budget_account_id);

ALTER TABLE simplefin_account_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE simplefin_account_links FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS simplefin_account_links_isolation ON simplefin_account_links;
CREATE POLICY simplefin_account_links_isolation ON simplefin_account_links FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

CREATE TABLE IF NOT EXISTS simplefin_ignored_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    external_account_id VARCHAR(255) NOT NULL,
    external_name VARCHAR(255) NOT NULL DEFAULT '',
    org_key TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, external_account_id)
);

ALTER TABLE simplefin_ignored_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE simplefin_ignored_accounts FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS simplefin_ignored_accounts_isolation ON simplefin_ignored_accounts;
CREATE POLICY simplefin_ignored_accounts_isolation ON simplefin_ignored_accounts FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

-- Backfill existing 1:1 SimpleFIN links
INSERT INTO simplefin_account_links (
    workspace_id,
    budget_account_id,
    external_account_id,
    external_name,
    last_balance,
    last_synced_at
)
SELECT
    a.workspace_id,
    a.id,
    a.external_account_id,
    a.name,
    a.current_balance,
    NOW()
FROM accounts a
WHERE a.external_account_id IS NOT NULL
  AND a.external_account_id <> ''
ON CONFLICT (workspace_id, external_account_id) DO NOTHING;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON simplefin_account_links, simplefin_ignored_accounts TO budget_app_user;
    END IF;
END
$$;
