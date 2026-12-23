CREATE TABLE IF NOT EXISTS receipt_rejected_matches (
    receipt_id UUID NOT NULL REFERENCES receipts(id) ON DELETE CASCADE,
    transaction_id UUID NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (receipt_id, transaction_id)
);

CREATE INDEX IF NOT EXISTS idx_receipt_rejected_matches_ws_tx
    ON receipt_rejected_matches(workspace_id, transaction_id);

ALTER TABLE receipt_rejected_matches ENABLE ROW LEVEL SECURITY;
ALTER TABLE receipt_rejected_matches FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS receipt_rejected_matches_isolation ON receipt_rejected_matches;
CREATE POLICY receipt_rejected_matches_isolation ON receipt_rejected_matches FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON receipt_rejected_matches TO budget_app_user;
    END IF;
END
$$;

-- Temporarily disable FORCE ROW LEVEL SECURITY so the deduplication CTE and
-- status backfill see all rows under a non-superuser migration role.
ALTER TABLE transaction_receipt_links NO FORCE ROW LEVEL SECURITY;
ALTER TABLE receipts NO FORCE ROW LEVEL SECURITY;

-- Deterministically deduplicate any pre-existing rows where multiple receipts
-- share the same transaction_id. Prefer splits_applied = TRUE, then MANUAL,
-- then earliest receipts.created_at, then lowest receipt_id.
WITH ranked AS (
    SELECT
        trl.transaction_id,
        trl.receipt_id,
        ROW_NUMBER() OVER (
            PARTITION BY trl.transaction_id
            ORDER BY
                r.splits_applied DESC,
                (r.status = 'MANUAL') DESC,
                r.created_at ASC,
                trl.receipt_id ASC
        ) AS rn
    FROM transaction_receipt_links trl
    JOIN receipts r ON r.id = trl.receipt_id
),
deleted AS (
    DELETE FROM transaction_receipt_links trl
    USING ranked
    WHERE trl.transaction_id = ranked.transaction_id
      AND trl.receipt_id = ranked.receipt_id
      AND ranked.rn > 1
    RETURNING trl.receipt_id
),
affected AS (
    SELECT DISTINCT receipt_id FROM deleted
),
link_counts AS (
    SELECT
        a.receipt_id,
        COUNT(trl.transaction_id) AS remaining_links
    FROM affected a
    LEFT JOIN transaction_receipt_links trl ON trl.receipt_id = a.receipt_id
    GROUP BY a.receipt_id
)
UPDATE receipts r
SET
    status = CASE
        WHEN lc.remaining_links = 0 THEN 'UNMATCHED'::receipt_status
        WHEN lc.remaining_links = 1 AND r.status = 'MATCHED_MULTI' THEN 'MATCHED_SINGLE'::receipt_status
        ELSE r.status
    END,
    splits_applied = CASE
        WHEN lc.remaining_links = 0 THEN FALSE
        ELSE r.splits_applied
    END,
    updated_at = NOW()
FROM link_counts lc
WHERE r.id = lc.receipt_id;

ALTER TABLE transaction_receipt_links FORCE ROW LEVEL SECURITY;
ALTER TABLE receipts FORCE ROW LEVEL SECURITY;

CREATE UNIQUE INDEX IF NOT EXISTS idx_tx_receipt_links_unique_tx
    ON transaction_receipt_links(transaction_id);
