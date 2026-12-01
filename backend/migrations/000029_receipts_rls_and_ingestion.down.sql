DROP FUNCTION IF EXISTS receipt_lookup_workspace_by_alias(TEXT);
DROP TRIGGER IF EXISTS trg_sync_platform_workspace_receipt_alias ON workspace_settings;
DROP FUNCTION IF EXISTS sync_platform_workspace_receipt_alias();

DROP INDEX IF EXISTS idx_platform_ws_meta_receipt_alias_local;
ALTER TABLE platform_workspace_metadata
    DROP COLUMN IF EXISTS inbound_receipt_alias_local;

ALTER TABLE workspace_settings
    DROP COLUMN IF EXISTS gmail_verification_dismissed_at,
    DROP COLUMN IF EXISTS gmail_verification_received_at;

DROP POLICY IF EXISTS receipt_attachments_isolation ON receipt_attachments;
ALTER TABLE receipt_attachments NO FORCE ROW LEVEL SECURITY;
ALTER TABLE receipt_attachments DISABLE ROW LEVEL SECURITY;
DROP TABLE IF EXISTS receipt_attachments CASCADE;

DROP POLICY IF EXISTS transaction_receipt_links_isolation ON transaction_receipt_links;
ALTER TABLE transaction_receipt_links NO FORCE ROW LEVEL SECURITY;
ALTER TABLE transaction_receipt_links DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS idx_tx_receipt_links_receipt_id;
ALTER TABLE transaction_receipt_links
    DROP COLUMN IF EXISTS workspace_id;

DROP POLICY IF EXISTS receipt_line_items_isolation ON receipt_line_items;
ALTER TABLE receipt_line_items NO FORCE ROW LEVEL SECURITY;
ALTER TABLE receipt_line_items DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS idx_receipt_line_items_receipt_id;
ALTER TABLE receipt_line_items
    DROP CONSTRAINT IF EXISTS receipt_line_items_quantity_check,
    DROP COLUMN IF EXISTS matched_transaction_id,
    DROP COLUMN IF EXISTS sort_order,
    DROP COLUMN IF EXISTS quantity,
    DROP COLUMN IF EXISTS workspace_id;

DROP INDEX IF EXISTS idx_receipts_workspace_status_created;
DROP INDEX IF EXISTS idx_receipts_workspace_message_id;

ALTER TABLE receipts NO FORCE ROW LEVEL SECURITY;
UPDATE receipts
SET total_amount = COALESCE(total_amount, 0.00),
    receipt_date = COALESCE(receipt_date, created_at::date)
WHERE total_amount IS NULL OR receipt_date IS NULL;
ALTER TABLE receipts FORCE ROW LEVEL SECURITY;

ALTER TABLE receipts
    DROP CONSTRAINT IF EXISTS receipts_source_check,
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS splits_applied,
    DROP COLUMN IF EXISTS message_id,
    DROP COLUMN IF EXISTS parse_error,
    DROP COLUMN IF EXISTS parse_method,
    DROP COLUMN IF EXISTS source,
    DROP COLUMN IF EXISTS discount_amount,
    DROP COLUMN IF EXISTS shipping_amount,
    DROP COLUMN IF EXISTS tax_amount,
    DROP COLUMN IF EXISTS raw_text,
    DROP COLUMN IF EXISTS subject,
    ALTER COLUMN total_amount SET NOT NULL,
    ALTER COLUMN receipt_date SET NOT NULL;
