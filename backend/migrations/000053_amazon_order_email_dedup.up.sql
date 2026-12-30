-- 000053: Amazon order email deduplication and companion linking.
--
-- Amazon sends several emails for one order (order confirmation, shipped, out for
-- delivery, delivered). Two kinds of message used to become false orphans:
--
--   1. Status-only emails carry an order number but no total and no line items.
--      They were inserted as UNMATCHED, failed to match for seven days, and were
--      then marked ORPHANED with a RECEIPT_ORPHANED push alert.
--   2. A second email for the same order carrying the same total could never claim
--      the bank charge, because idx_tx_receipt_links_unique_tx keeps
--      transaction_receipt_links UNIQUE(transaction_id). The extra email stayed
--      UNMATCHED until it turned ORPHANED.
--
-- This migration adds the companion link that surfaces those emails from the
-- canonical receipt's Original Email modal, and clears the existing backlog.
-- UNIQUE(transaction_id) is deliberately left intact: one charge still maps to at
-- most one receipt, and the extra emails stay inspectable instead of competing.
--
-- The three same-order/same-total backfill passes below rank candidate receipts
-- with the identical ordering (splits, then MANUAL, then owning a charge, then
-- most line items, then having a tax amount, then oldest first). Keep the three
-- copies in sync, and keep amazonReceiptRankOrder in
-- internal/receipts/amazon_dedup.go in sync too. The Backfill 2 canon ranking
-- follows the same shape but additionally prefers a receipt that carries money
-- over an older status-only row, so a priced confirmation outranks the shipped
-- notice that arrived before it. That preference must stay NULL-safe: the
-- has_price flag is wrapped in COALESCE because status-only rows have
-- total_amount NULL, and PostgreSQL sorts NULLs FIRST under ORDER BY ... DESC:
-- a bare (total_amount > 0) would rank the status-only emails ahead of the
-- priced receipt and invert the preference.

ALTER TABLE receipts
    ADD COLUMN IF NOT EXISTS duplicate_of_receipt_id UUID
        REFERENCES receipts(id) ON DELETE SET NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'receipts_duplicate_of_not_self'
    ) THEN
        ALTER TABLE receipts
            ADD CONSTRAINT receipts_duplicate_of_not_self
            CHECK (duplicate_of_receipt_id IS NULL OR duplicate_of_receipt_id <> id);
    END IF;
END
$$;

CREATE INDEX IF NOT EXISTS idx_receipts_duplicate_of
    ON receipts(duplicate_of_receipt_id)
    WHERE duplicate_of_receipt_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_receipts_ws_order_id
    ON receipts(workspace_id, order_id)
    WHERE order_id IS NOT NULL;

-- The backfill below reads and writes rows across every workspace, so it needs the
-- same temporary FORCE ROW LEVEL SECURITY release that 000049 used for its dedup
-- pass. It is restored at the end of this file.
ALTER TABLE receipt_line_items NO FORCE ROW LEVEL SECURITY;
ALTER TABLE transaction_receipt_links NO FORCE ROW LEVEL SECURITY;
ALTER TABLE receipts NO FORCE ROW LEVEL SECURITY;

-- ---------------------------------------------------------------------------
-- Backfill 1: same order, same rounded total.
--
-- Partition on (workspace_id, order_id, ROUND(total_amount, 2)) and pick one
-- canonical winner per partition. The winner's status, splits_applied,
-- total_amount, and transaction_receipt_links are never touched; only missing
-- metadata and missing line items are filled in.
-- ---------------------------------------------------------------------------

-- 1a. Fill tax / shipping / discount / date on the winner from the best-ranked
--     row that actually carries a value. The winner is never enriched when it is
--     MANUAL or already split: the ranking prefers exactly those rows, and both
--     Backfill 1b and the live enrichment path (enrichCanonicalAmazonReceiptTx)
--     refuse to touch user-reviewed or split receipts, so 1a must agree.
WITH cand AS (
    SELECT
        r.id,
        r.workspace_id,
        r.order_id,
        ROUND(r.total_amount, 2) AS total_rounded,
        r.status::text AS status,
        r.splits_applied,
        r.tax_amount,
        r.shipping_amount,
        r.discount_amount,
        r.receipt_date,
        r.created_at,
        (SELECT COUNT(*) FROM transaction_receipt_links trl WHERE trl.receipt_id = r.id) AS link_count,
        (SELECT COUNT(*) FROM receipt_line_items rli WHERE rli.receipt_id = r.id) AS item_count
    FROM receipts r
    WHERE r.source = 'EMAIL'
      AND LOWER(r.merchant_name) LIKE 'amazon%'
      AND r.order_id ~ '^[0-9]{3}-[0-9]{7}-[0-9]{7}$'
      AND r.total_amount IS NOT NULL
      AND r.total_amount > 0
      AND r.status NOT IN ('HANDLED_SYSTEM'::receipt_status, 'DISMISSED'::receipt_status)
),
ranked AS (
    SELECT c.*, ROW_NUMBER() OVER (
        PARTITION BY c.workspace_id, c.order_id, c.total_rounded
        ORDER BY
            c.splits_applied DESC,
            (c.status = 'MANUAL') DESC,
            (c.link_count > 0) DESC,
            c.item_count DESC,
            (c.tax_amount IS NOT NULL) DESC,
            c.created_at ASC,
            c.id ASC
    ) AS rn
    FROM cand c
),
winners AS (
    SELECT * FROM ranked WHERE rn = 1
),
meta AS (
    SELECT
        w.id AS winner_id,
        (SELECT t.tax_amount FROM ranked t
          WHERE t.workspace_id = w.workspace_id
            AND t.order_id = w.order_id
            AND t.total_rounded = w.total_rounded
            AND t.tax_amount IS NOT NULL
          ORDER BY t.rn ASC LIMIT 1) AS tax_amount,
        (SELECT t.shipping_amount FROM ranked t
          WHERE t.workspace_id = w.workspace_id
            AND t.order_id = w.order_id
            AND t.total_rounded = w.total_rounded
            AND t.shipping_amount IS NOT NULL
          ORDER BY t.rn ASC LIMIT 1) AS shipping_amount,
        (SELECT t.discount_amount FROM ranked t
          WHERE t.workspace_id = w.workspace_id
            AND t.order_id = w.order_id
            AND t.total_rounded = w.total_rounded
            AND t.discount_amount IS NOT NULL
          ORDER BY t.rn ASC LIMIT 1) AS discount_amount,
        (SELECT t.receipt_date FROM ranked t
          WHERE t.workspace_id = w.workspace_id
            AND t.order_id = w.order_id
            AND t.total_rounded = w.total_rounded
            AND t.receipt_date IS NOT NULL
          ORDER BY t.rn ASC LIMIT 1) AS receipt_date
    FROM winners w
)
UPDATE receipts w
SET
    tax_amount = COALESCE(w.tax_amount, m.tax_amount),
    shipping_amount = COALESCE(w.shipping_amount, m.shipping_amount),
    discount_amount = COALESCE(w.discount_amount, m.discount_amount),
    receipt_date = COALESCE(w.receipt_date, m.receipt_date),
    updated_at = NOW()
FROM meta m
WHERE w.id = m.winner_id
  AND w.status <> 'MANUAL'::receipt_status
  AND w.splits_applied = FALSE
  AND (
       (w.tax_amount IS NULL AND m.tax_amount IS NOT NULL)
    OR (w.shipping_amount IS NULL AND m.shipping_amount IS NOT NULL)
    OR (w.discount_amount IS NULL AND m.discount_amount IS NOT NULL)
    OR (w.receipt_date IS NULL AND m.receipt_date IS NOT NULL)
  );

-- 1b. Upgrade the winner's line items only when it has none of its own and the
--     best-ranked loser that does have line items is itemized. A winner that has
--     already been split, been marked MANUAL, or carries line items bound to a
--     transaction is left alone, because replacing those rows would drop
--     matched_transaction_id.
WITH cand AS (
    SELECT
        r.id,
        r.workspace_id,
        r.order_id,
        ROUND(r.total_amount, 2) AS total_rounded,
        r.status::text AS status,
        r.splits_applied,
        r.tax_amount,
        r.created_at,
        (SELECT COUNT(*) FROM transaction_receipt_links trl WHERE trl.receipt_id = r.id) AS link_count,
        (SELECT COUNT(*) FROM receipt_line_items rli WHERE rli.receipt_id = r.id) AS item_count,
        (SELECT COUNT(*) FROM receipt_line_items rli
          WHERE rli.receipt_id = r.id AND rli.matched_transaction_id IS NOT NULL) AS matched_item_count
    FROM receipts r
    WHERE r.source = 'EMAIL'
      AND LOWER(r.merchant_name) LIKE 'amazon%'
      AND r.order_id ~ '^[0-9]{3}-[0-9]{7}-[0-9]{7}$'
      AND r.total_amount IS NOT NULL
      AND r.total_amount > 0
      AND r.status NOT IN ('HANDLED_SYSTEM'::receipt_status, 'DISMISSED'::receipt_status)
),
ranked AS (
    SELECT c.*, ROW_NUMBER() OVER (
        PARTITION BY c.workspace_id, c.order_id, c.total_rounded
        ORDER BY
            c.splits_applied DESC,
            (c.status = 'MANUAL') DESC,
            (c.link_count > 0) DESC,
            c.item_count DESC,
            (c.tax_amount IS NOT NULL) DESC,
            c.created_at ASC,
            c.id ASC
    ) AS rn
    FROM cand c
),
winners AS (
    SELECT * FROM ranked
    WHERE rn = 1
      AND item_count = 0
      AND matched_item_count = 0
      AND splits_applied = FALSE
      AND status <> 'MANUAL'
),
itemized_losers AS (
    SELECT
        rk.id AS loser_id,
        w.id AS winner_id,
        w.workspace_id,
        ROW_NUMBER() OVER (PARTITION BY w.id ORDER BY rk.rn ASC) AS loser_rank
    FROM ranked rk
    JOIN winners w
      ON w.workspace_id = rk.workspace_id
     AND w.order_id = rk.order_id
     AND w.total_rounded = rk.total_rounded
    WHERE rk.rn > 1
      AND rk.status IN ('UNMATCHED', 'ORPHANED')
      AND rk.splits_applied = FALSE
      AND rk.link_count = 0
      AND EXISTS (
          SELECT 1 FROM receipt_line_items rli WHERE rli.receipt_id = rk.id
      )
),
best_loser AS (
    SELECT winner_id, workspace_id, loser_id
    FROM itemized_losers
    WHERE loser_rank = 1
)
INSERT INTO receipt_line_items (
    workspace_id, receipt_id, description, amount, quantity, sort_order, suggested_category_id
)
SELECT
    bl.workspace_id,
    bl.winner_id,
    src.description,
    src.amount,
    src.quantity,
    src.sort_order,
    src.suggested_category_id
FROM best_loser bl
JOIN receipt_line_items src ON src.receipt_id = bl.loser_id
ORDER BY bl.winner_id ASC, src.sort_order ASC, src.created_at ASC;

-- 1c. Park the surplus emails. Only rows that are still awaiting review, hold no
--     split, and own no bank charge are touched; anything a user acted on keeps
--     its status and stays visible. The target filters mirror the candidate CTE
--     (EMAIL source, Amazon merchant): parking is irreversible for a user's
--     review queue, so an UPLOAD receipt or a different retailer's receipt that
--     happens to share the order number and rounded total must never be swept up.
WITH cand AS (
    SELECT
        r.id,
        r.workspace_id,
        r.order_id,
        ROUND(r.total_amount, 2) AS total_rounded,
        r.status::text AS status,
        r.splits_applied,
        r.tax_amount,
        r.created_at,
        (SELECT COUNT(*) FROM transaction_receipt_links trl WHERE trl.receipt_id = r.id) AS link_count,
        (SELECT COUNT(*) FROM receipt_line_items rli WHERE rli.receipt_id = r.id) AS item_count
    FROM receipts r
    WHERE r.source = 'EMAIL'
      AND LOWER(r.merchant_name) LIKE 'amazon%'
      AND r.order_id ~ '^[0-9]{3}-[0-9]{7}-[0-9]{7}$'
      AND r.total_amount IS NOT NULL
      AND r.total_amount > 0
      AND r.status NOT IN ('HANDLED_SYSTEM'::receipt_status, 'DISMISSED'::receipt_status)
),
ranked AS (
    SELECT c.*, ROW_NUMBER() OVER (
        PARTITION BY c.workspace_id, c.order_id, c.total_rounded
        ORDER BY
            c.splits_applied DESC,
            (c.status = 'MANUAL') DESC,
            (c.link_count > 0) DESC,
            c.item_count DESC,
            (c.tax_amount IS NOT NULL) DESC,
            c.created_at ASC,
            c.id ASC
    ) AS rn
    FROM cand c
)
UPDATE receipts r
SET
    status = 'HANDLED_SYSTEM'::receipt_status,
    duplicate_of_receipt_id = w.id,
    parse_error = NULL,
    updated_at = NOW()
FROM ranked w
WHERE w.rn = 1
  AND w.workspace_id = r.workspace_id
  AND w.order_id = r.order_id
  AND w.total_rounded = ROUND(r.total_amount, 2)
  AND r.id <> w.id
  AND r.source = 'EMAIL'
  AND LOWER(r.merchant_name) LIKE 'amazon%'
  AND r.status IN ('UNMATCHED'::receipt_status, 'ORPHANED'::receipt_status)
  AND r.splits_applied = FALSE
  AND NOT EXISTS (
      SELECT 1 FROM transaction_receipt_links trl WHERE trl.receipt_id = r.id
  );

-- ---------------------------------------------------------------------------
-- Backfill 2: no-amount Amazon status emails.
--
-- Shipped / out for delivery / delivered notices carry an order number and no
-- money at all. They can never match a charge, so they are parked as
-- HANDLED_SYSTEM and linked to the order's canonical receipt when one exists.
--
-- The canon ranking below prefers a receipt that actually carries money
-- (has_price) over an older status-only row: a shipped notice routinely arrives
-- before the order confirmation, and without that preference the oldest status
-- email would win on created_at and the priced confirmation would never become
-- the head the others hang from. has_price is NULL-safe on purpose: status-only
-- rows have total_amount NULL, (NULL > 0) is NULL, and PostgreSQL orders NULLs
-- FIRST under DESC, which would put the status-only emails back on top.
-- ---------------------------------------------------------------------------

WITH targets AS (
    SELECT r.id, r.workspace_id, r.order_id
    FROM receipts r
    WHERE r.source = 'EMAIL'
      AND LOWER(r.merchant_name) LIKE 'amazon%'
      AND r.order_id ~ '^[0-9]{3}-[0-9]{7}-[0-9]{7}$'
      AND r.status IN ('UNMATCHED'::receipt_status, 'ORPHANED'::receipt_status)
      AND r.splits_applied = FALSE
      AND (r.total_amount IS NULL OR r.total_amount <= 0)
      AND NOT EXISTS (
          SELECT 1 FROM receipt_line_items rli WHERE rli.receipt_id = r.id
      )
      AND NOT EXISTS (
          SELECT 1 FROM transaction_receipt_links trl WHERE trl.receipt_id = r.id
      )
),
canon AS (
    SELECT
        r.id,
        r.workspace_id,
        r.order_id,
        r.status::text AS status,
        r.splits_applied,
        r.created_at,
        COALESCE(r.total_amount > 0, FALSE) AS has_price,
        (SELECT COUNT(*) FROM receipt_line_items rli WHERE rli.receipt_id = r.id) AS item_count
    FROM receipts r
    WHERE r.source = 'EMAIL'
      AND LOWER(r.merchant_name) LIKE 'amazon%'
      AND r.order_id ~ '^[0-9]{3}-[0-9]{7}-[0-9]{7}$'
      AND r.status NOT IN ('HANDLED_SYSTEM'::receipt_status, 'DISMISSED'::receipt_status)
),
ranked_canon AS (
    SELECT c.*, ROW_NUMBER() OVER (
        PARTITION BY c.workspace_id, c.order_id
        ORDER BY
            c.splits_applied DESC,
            (c.status = 'MANUAL') DESC,
            (c.status IN ('MATCHED_SINGLE', 'MATCHED_MULTI')) DESC,
            (c.has_price) DESC,
            c.item_count DESC,
            c.created_at ASC,
            c.id ASC
    ) AS rn
    FROM canon c
)
UPDATE receipts r
SET
    status = 'HANDLED_SYSTEM'::receipt_status,
    duplicate_of_receipt_id = rc.id,
    parse_error = NULL,
    updated_at = NOW()
FROM targets t
LEFT JOIN ranked_canon rc
    ON rc.workspace_id = t.workspace_id
   AND rc.order_id = t.order_id
   AND rc.rn = 1
   AND rc.id <> t.id
WHERE r.id = t.id;

ALTER TABLE receipts FORCE ROW LEVEL SECURITY;
ALTER TABLE transaction_receipt_links FORCE ROW LEVEL SECURITY;
ALTER TABLE receipt_line_items FORCE ROW LEVEL SECURITY;