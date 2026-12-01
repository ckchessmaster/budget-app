-- Milestone 6 (M6.1): Receipt ingestion schema extensions, tenant RLS for receipt child tables,
-- attachment storage, Gmail forwarding verification timestamps, and non-superuser alias lookup.

-- 1. Extend receipts for email/upload/manual ingestion, nullable fields for system/unparsed rows,
--    and idempotent webhook deduplication.
ALTER TABLE receipts
    ALTER COLUMN total_amount DROP NOT NULL,
    ALTER COLUMN receipt_date DROP NOT NULL;

ALTER TABLE receipts
    ADD COLUMN IF NOT EXISTS subject TEXT,
    ADD COLUMN IF NOT EXISTS raw_text TEXT,
    ADD COLUMN IF NOT EXISTS tax_amount NUMERIC(12, 2),
    ADD COLUMN IF NOT EXISTS shipping_amount NUMERIC(12, 2),
    ADD COLUMN IF NOT EXISTS discount_amount NUMERIC(12, 2),
    ADD COLUMN IF NOT EXISTS source VARCHAR(32) NOT NULL DEFAULT 'EMAIL',
    ADD COLUMN IF NOT EXISTS parse_method VARCHAR(32),
    ADD COLUMN IF NOT EXISTS parse_error TEXT,
    ADD COLUMN IF NOT EXISTS message_id VARCHAR(255),
    ADD COLUMN IF NOT EXISTS splits_applied BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'receipts_source_check'
    ) THEN
        ALTER TABLE receipts
            ADD CONSTRAINT receipts_source_check CHECK (source IN ('EMAIL', 'UPLOAD', 'MANUAL'));
    END IF;
END
$$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_receipts_workspace_message_id
    ON receipts(workspace_id, message_id)
    WHERE message_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_receipts_workspace_status_created
    ON receipts(workspace_id, status, created_at DESC);

-- 2. Add workspace_id and FORCE RLS to receipt_line_items and transaction_receipt_links.
ALTER TABLE receipt_line_items
    ADD COLUMN IF NOT EXISTS workspace_id UUID REFERENCES workspaces(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS quantity INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS sort_order INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS matched_transaction_id UUID REFERENCES transactions(id) ON DELETE SET NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'receipt_line_items_quantity_check'
    ) THEN
        ALTER TABLE receipt_line_items
            ADD CONSTRAINT receipt_line_items_quantity_check CHECK (quantity > 0);
    END IF;
END
$$;

ALTER TABLE transaction_receipt_links
    ADD COLUMN IF NOT EXISTS workspace_id UUID REFERENCES workspaces(id) ON DELETE CASCADE;

ALTER TABLE receipts NO FORCE ROW LEVEL SECURITY;

UPDATE receipt_line_items rli
SET workspace_id = r.workspace_id
FROM receipts r
WHERE rli.receipt_id = r.id
  AND rli.workspace_id IS NULL;

UPDATE transaction_receipt_links trl
SET workspace_id = r.workspace_id
FROM receipts r
WHERE trl.receipt_id = r.id
  AND trl.workspace_id IS NULL;

ALTER TABLE receipts FORCE ROW LEVEL SECURITY;

ALTER TABLE receipt_line_items
    ALTER COLUMN workspace_id SET NOT NULL;

ALTER TABLE transaction_receipt_links
    ALTER COLUMN workspace_id SET NOT NULL;

CREATE INDEX IF NOT EXISTS idx_receipt_line_items_receipt_id
    ON receipt_line_items(receipt_id, sort_order);

CREATE INDEX IF NOT EXISTS idx_tx_receipt_links_receipt_id
    ON transaction_receipt_links(receipt_id);

ALTER TABLE receipt_line_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE receipt_line_items FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS receipt_line_items_isolation ON receipt_line_items;
CREATE POLICY receipt_line_items_isolation ON receipt_line_items FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

ALTER TABLE transaction_receipt_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE transaction_receipt_links FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS transaction_receipt_links_isolation ON transaction_receipt_links;
CREATE POLICY transaction_receipt_links_isolation ON transaction_receipt_links FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

-- 3. Dedicated attachment table (5 MB cap) so receipt list queries never load BYTEA blobs.
CREATE TABLE IF NOT EXISTS receipt_attachments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    receipt_id UUID NOT NULL REFERENCES receipts(id) ON DELETE CASCADE,
    filename VARCHAR(255) NOT NULL DEFAULT '',
    content_type VARCHAR(120) NOT NULL,
    size_bytes INT NOT NULL CHECK (size_bytes >= 0 AND size_bytes <= 5242880),
    data BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_receipt_attachments_receipt
    ON receipt_attachments(receipt_id);

ALTER TABLE receipt_attachments ENABLE ROW LEVEL SECURITY;
ALTER TABLE receipt_attachments FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS receipt_attachments_isolation ON receipt_attachments;
CREATE POLICY receipt_attachments_isolation ON receipt_attachments FOR ALL USING (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
) WITH CHECK (
    (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
    AND workspace_id IN (SELECT id FROM workspaces)
);

-- 4. Track Gmail forwarding verification detection and dismissal timestamps.
ALTER TABLE workspace_settings
    ADD COLUMN IF NOT EXISTS gmail_verification_received_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS gmail_verification_dismissed_at TIMESTAMPTZ;

-- 5. Non-superuser FORCE RLS-safe inbound alias lookup via platform_workspace_metadata.
ALTER TABLE platform_workspace_metadata
    ADD COLUMN IF NOT EXISTS inbound_receipt_alias_local VARCHAR(100);

CREATE UNIQUE INDEX IF NOT EXISTS idx_platform_ws_meta_receipt_alias_local
    ON platform_workspace_metadata (LOWER(inbound_receipt_alias_local))
    WHERE inbound_receipt_alias_local IS NOT NULL;

ALTER TABLE workspace_settings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE platform_workspace_metadata NO FORCE ROW LEVEL SECURITY;

UPDATE platform_workspace_metadata pwm
SET inbound_receipt_alias_local = LOWER(NULLIF(SPLIT_PART(TRIM(ws.inbound_receipt_alias), '@', 1), ''))
FROM workspace_settings ws
WHERE ws.workspace_id = pwm.workspace_id
  AND NULLIF(TRIM(ws.inbound_receipt_alias), '') IS NOT NULL;

ALTER TABLE workspace_settings FORCE ROW LEVEL SECURITY;
ALTER TABLE platform_workspace_metadata FORCE ROW LEVEL SECURITY;

CREATE OR REPLACE FUNCTION sync_platform_workspace_receipt_alias() RETURNS TRIGGER AS $$
DECLARE
    prev_mode TEXT;
    local_part TEXT;
BEGIN
    local_part := LOWER(NULLIF(SPLIT_PART(TRIM(NEW.inbound_receipt_alias), '@', 1), ''));
    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        UPDATE platform_workspace_metadata
        SET inbound_receipt_alias_local = local_part
        WHERE workspace_id = NEW.workspace_id;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DROP TRIGGER IF EXISTS trg_sync_platform_workspace_receipt_alias ON workspace_settings;
CREATE TRIGGER trg_sync_platform_workspace_receipt_alias
AFTER INSERT OR UPDATE OF inbound_receipt_alias ON workspace_settings
FOR EACH ROW EXECUTE FUNCTION sync_platform_workspace_receipt_alias();

CREATE OR REPLACE FUNCTION receipt_lookup_workspace_by_alias(p_local_part TEXT)
RETURNS TABLE (
    workspace_id UUID,
    user_id UUID,
    is_demo BOOLEAN
) AS $$
DECLARE
    prev_mode TEXT;
    clean_local TEXT;
BEGIN
    clean_local := LOWER(NULLIF(TRIM(p_local_part), ''));
    IF clean_local IS NULL THEN
        RETURN;
    END IF;

    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        RETURN QUERY
        SELECT
            pwm.workspace_id,
            COALESCE(
                pwm.owner_user_id,
                (
                    SELECT m.user_id
                    FROM platform_workspace_members m
                    WHERE m.workspace_id = pwm.workspace_id
                    ORDER BY (m.role = 'owner') DESC, m.user_id ASC
                    LIMIT 1
                )
            ) AS user_id,
            pwm.is_demo
        FROM platform_workspace_metadata pwm
        WHERE LOWER(pwm.inbound_receipt_alias_local) = clean_local
        LIMIT 1;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON receipt_line_items, transaction_receipt_links, receipt_attachments TO budget_app_user;
        GRANT EXECUTE ON FUNCTION
            sync_platform_workspace_receipt_alias(),
            receipt_lookup_workspace_by_alias(TEXT)
        TO budget_app_user;
    END IF;
END
$$;
