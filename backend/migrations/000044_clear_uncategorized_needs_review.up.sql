-- Clear stale needs_review = TRUE on uncategorized non-split transactions
-- (e.g. from prior receipt matching that flagged uncategorized rows for review).
UPDATE transactions t
SET needs_review = FALSE
WHERE t.needs_review = TRUE
  AND t.category_id IS NULL
  AND t.planned_income_id IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM transactions c
      WHERE c.parent_transaction_id = t.id
        AND c.workspace_id = t.workspace_id
  );
