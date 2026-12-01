ALTER TABLE monthly_budget_metadata
    DROP COLUMN IF EXISTS deficit_deferred_amount,
    DROP COLUMN IF EXISTS deficit_deferred_at;

DROP INDEX IF EXISTS idx_budget_reallocations_batch;
DROP INDEX IF EXISTS idx_budget_reallocations_ws_month;

ALTER TABLE budget_reallocations
    DROP CONSTRAINT IF EXISTS budget_reallocations_source_consistency_chk,
    DROP CONSTRAINT IF EXISTS budget_reallocations_source_type_chk;

DELETE FROM budget_reallocations
WHERE from_category_id IS NULL;

ALTER TABLE budget_reallocations
    DROP COLUMN IF EXISTS batch_id,
    DROP COLUMN IF EXISTS source_type;

ALTER TABLE budget_reallocations
    ALTER COLUMN from_category_id SET NOT NULL;
