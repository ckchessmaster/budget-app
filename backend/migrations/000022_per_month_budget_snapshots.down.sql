ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_target_chk,
    ADD CONSTRAINT categorization_rules_target_chk CHECK (
        (category_id IS NOT NULL) <> (planned_income_name IS NOT NULL AND planned_income_name <> '')
    );

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_category_id_fkey,
    ADD CONSTRAINT categorization_rules_category_id_fkey
        FOREIGN KEY (category_id) REFERENCES categories(id) ON DELETE CASCADE;

ALTER TABLE categorization_rules
    DROP COLUMN IF EXISTS target_category_name;

ALTER TABLE month_end_rollover_runs
    DROP COLUMN IF EXISTS created_target_month,
    DROP COLUMN IF EXISTS prior_target_carryovers;

ALTER TABLE budget_reallocations
    DROP COLUMN IF EXISTS is_rollover_sweep;

DROP TABLE IF EXISTS monthly_budget_metadata;

ALTER TABLE monthly_category_budgets
    DROP COLUMN IF EXISTS budget_alert_threshold_pct,
    DROP COLUMN IF EXISTS budget_alert_enabled,
    DROP COLUMN IF EXISTS sort_order,
    DROP COLUMN IF EXISTS target_cadence,
    DROP COLUMN IF EXISTS target_date,
    DROP COLUMN IF EXISTS target_amount,
    DROP COLUMN IF EXISTS held_in_account_id,
    DROP COLUMN IF EXISTS sweep_target_category_id,
    DROP COLUMN IF EXISTS rollover_mode,
    DROP COLUMN IF EXISTS group_name,
    DROP COLUMN IF EXISTS name;
