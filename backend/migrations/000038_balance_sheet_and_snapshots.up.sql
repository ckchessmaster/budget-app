CREATE TABLE IF NOT EXISTS manual_balance_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name VARCHAR(150) NOT NULL,
    category VARCHAR(32) NOT NULL CHECK (category IN ('REAL_ESTATE', 'VEHICLE', 'OTHER_ASSET', 'OTHER_LIABILITY')),
    current_value NUMERIC(12, 2) NOT NULL CHECK (current_value >= 0),
    linked_loan_account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    last_valued_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT manual_balance_items_liability_no_loan CHECK (
        category <> 'OTHER_LIABILITY' OR linked_loan_account_id IS NULL
    )
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_manual_balance_items_unique_linked_loan
    ON manual_balance_items (workspace_id, linked_loan_account_id)
    WHERE linked_loan_account_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_manual_balance_items_workspace
    ON manual_balance_items (workspace_id, category, name);

ALTER TABLE manual_balance_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE manual_balance_items FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS manual_balance_items_isolation ON manual_balance_items;
CREATE POLICY manual_balance_items_isolation ON manual_balance_items FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

CREATE TABLE IF NOT EXISTS net_worth_snapshots (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    snapshot_month DATE NOT NULL,
    cash_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    investment_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    manual_assets_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    illiquid_assets_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    credit_card_debt_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    loan_debt_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    linked_loan_debt_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    manual_liabilities_total NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    total_assets NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    total_debt NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    net_worth NUMERIC(12, 2) NOT NULL DEFAULT 0.00,
    captured_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, snapshot_month)
);

CREATE INDEX IF NOT EXISTS idx_net_worth_snapshots_ws_month
    ON net_worth_snapshots (workspace_id, snapshot_month DESC);

ALTER TABLE net_worth_snapshots ENABLE ROW LEVEL SECURITY;
ALTER TABLE net_worth_snapshots FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS net_worth_snapshots_isolation ON net_worth_snapshots;
CREATE POLICY net_worth_snapshots_isolation ON net_worth_snapshots FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);
