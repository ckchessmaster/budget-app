-- Per-month category & group snapshots, rollover reopen metadata, and orphaned rule safety.

ALTER TABLE monthly_category_budgets
    ADD COLUMN IF NOT EXISTS name VARCHAR(100),
    ADD COLUMN IF NOT EXISTS group_name VARCHAR(100),
    ADD COLUMN IF NOT EXISTS rollover_mode rollover_type,
    ADD COLUMN IF NOT EXISTS sweep_target_category_id UUID REFERENCES categories(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS held_in_account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS target_amount NUMERIC(12, 2),
    ADD COLUMN IF NOT EXISTS target_date DATE,
    ADD COLUMN IF NOT EXISTS target_cadence goal_cadence,
    ADD COLUMN IF NOT EXISTS sort_order INT,
    ADD COLUMN IF NOT EXISTS budget_alert_enabled BOOLEAN,
    ADD COLUMN IF NOT EXISTS budget_alert_threshold_pct INT;

UPDATE monthly_category_budgets mcb
SET name = c.name,
    group_name = c.group_name,
    rollover_mode = c.rollover_mode,
    sweep_target_category_id = c.sweep_target_category_id,
    held_in_account_id = c.held_in_account_id,
    target_amount = c.target_amount,
    target_date = c.target_date,
    target_cadence = c.target_cadence,
    sort_order = c.sort_order,
    budget_alert_enabled = c.budget_alert_enabled,
    budget_alert_threshold_pct = c.budget_alert_threshold_pct
FROM categories c
WHERE mcb.category_id = c.id
  AND mcb.workspace_id = c.workspace_id;

CREATE TABLE IF NOT EXISTS monthly_budget_metadata (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    year_month DATE NOT NULL,
    group_order JSONB NOT NULL DEFAULT '[]'::jsonb,
    group_colors JSONB NOT NULL DEFAULT '{}'::jsonb,
    empty_groups JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, year_month)
);

ALTER TABLE monthly_budget_metadata ENABLE ROW LEVEL SECURITY;
ALTER TABLE monthly_budget_metadata FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS monthly_budget_metadata_isolation ON monthly_budget_metadata;
CREATE POLICY monthly_budget_metadata_isolation ON monthly_budget_metadata
    FOR ALL
    USING (workspace_id IN (SELECT id FROM workspaces))
    WITH CHECK (workspace_id IN (SELECT id FROM workspaces));

INSERT INTO monthly_budget_metadata (workspace_id, year_month)
SELECT DISTINCT workspace_id, year_month
FROM monthly_category_budgets
ON CONFLICT (workspace_id, year_month) DO NOTHING;

-- For existing workspaces that have categories but never visited any month yet,
-- materialize the current UTC month snapshot so existing setups remain visible.
INSERT INTO monthly_budget_metadata (workspace_id, year_month)
SELECT DISTINCT c.workspace_id, date_trunc('month', NOW() AT TIME ZONE 'UTC')::date
FROM categories c
WHERE NOT EXISTS (
    SELECT 1 FROM monthly_budget_metadata m WHERE m.workspace_id = c.workspace_id
)
ON CONFLICT (workspace_id, year_month) DO NOTHING;

INSERT INTO monthly_category_budgets (
    workspace_id, category_id, year_month, original_planned, carryover_balance,
    name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
    target_amount, target_date, target_cadence, sort_order,
    budget_alert_enabled, budget_alert_threshold_pct
)
SELECT c.workspace_id,
       c.id,
       m.year_month,
       c.monthly_budget,
       0.00,
       c.name,
       c.group_name,
       c.rollover_mode,
       c.sweep_target_category_id,
       c.held_in_account_id,
       c.target_amount,
       c.target_date,
       c.target_cadence,
       c.sort_order,
       c.budget_alert_enabled,
       c.budget_alert_threshold_pct
FROM categories c
INNER JOIN monthly_budget_metadata m ON m.workspace_id = c.workspace_id
WHERE m.year_month = date_trunc('month', NOW() AT TIME ZONE 'UTC')::date
ON CONFLICT (workspace_id, category_id, year_month) DO NOTHING;

ALTER TABLE budget_reallocations
    ADD COLUMN IF NOT EXISTS is_rollover_sweep BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE budget_reallocations
SET is_rollover_sweep = TRUE
WHERE reason LIKE 'Month-end rollover sweep (%';

ALTER TABLE month_end_rollover_runs
    ADD COLUMN IF NOT EXISTS prior_target_carryovers JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS created_target_month BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE categorization_rules
    ADD COLUMN IF NOT EXISTS target_category_name VARCHAR(100);

UPDATE categorization_rules r
SET target_category_name = c.name
FROM categories c
WHERE r.category_id = c.id
  AND r.workspace_id = c.workspace_id
  AND (r.target_category_name IS NULL OR r.target_category_name = '');

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_category_id_fkey,
    ADD CONSTRAINT categorization_rules_category_id_fkey
        FOREIGN KEY (category_id) REFERENCES categories(id) ON DELETE SET NULL;

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_target_chk,
    ADD CONSTRAINT categorization_rules_target_chk CHECK (
        NOT (category_id IS NOT NULL AND planned_income_name IS NOT NULL AND planned_income_name <> '')
    );
