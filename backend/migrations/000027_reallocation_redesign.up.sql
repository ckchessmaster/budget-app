ALTER TABLE budget_reallocations
    ALTER COLUMN from_category_id DROP NOT NULL;

ALTER TABLE budget_reallocations
    ADD COLUMN IF NOT EXISTS source_type VARCHAR(32) NOT NULL DEFAULT 'CATEGORY',
    ADD COLUMN IF NOT EXISTS batch_id UUID;

ALTER TABLE budget_reallocations
    DROP CONSTRAINT IF EXISTS budget_reallocations_source_type_chk,
    ADD CONSTRAINT budget_reallocations_source_type_chk CHECK (
        source_type IN ('CATEGORY', 'LEFT_TO_BUDGET', 'SAVINGS_DRAW')
    );

ALTER TABLE budget_reallocations
    DROP CONSTRAINT IF EXISTS budget_reallocations_source_consistency_chk,
    ADD CONSTRAINT budget_reallocations_source_consistency_chk CHECK (
        (source_type = 'CATEGORY' AND from_category_id IS NOT NULL AND from_category_id <> to_category_id) OR
        (source_type IN ('LEFT_TO_BUDGET', 'SAVINGS_DRAW') AND from_category_id IS NULL)
    );

CREATE INDEX IF NOT EXISTS idx_budget_reallocations_ws_month
    ON budget_reallocations(workspace_id, year_month);

CREATE INDEX IF NOT EXISTS idx_budget_reallocations_batch
    ON budget_reallocations(workspace_id, batch_id)
    WHERE batch_id IS NOT NULL;

ALTER TABLE monthly_budget_metadata
    ADD COLUMN IF NOT EXISTS deficit_deferred_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS deficit_deferred_amount NUMERIC(12, 2);
