-- Plaid integration: system settings, per-workspace quotas, items, accounts,
-- synthetic Venmo transfer markers, and RLS / SECURITY DEFINER helpers.

-- 1. System-wide Plaid settings (single-row config table)
CREATE TABLE plaid_system_settings (
    id                 INT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    is_trial_mode      BOOLEAN NOT NULL DEFAULT TRUE,
    global_item_limit  INT NOT NULL DEFAULT 10 CHECK (global_item_limit >= 0),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO plaid_system_settings (id, is_trial_mode, global_item_limit)
VALUES (1, TRUE, 10)
ON CONFLICT (id) DO NOTHING;

ALTER TABLE plaid_system_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE plaid_system_settings FORCE ROW LEVEL SECURITY;

CREATE POLICY plaid_system_settings_select ON plaid_system_settings FOR SELECT USING (
    current_app_user_id() IS NOT NULL OR is_platform_admin_mode()
);
CREATE POLICY plaid_system_settings_admin_write ON plaid_system_settings FOR INSERT WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY plaid_system_settings_admin_update ON plaid_system_settings FOR UPDATE USING (
    is_platform_admin_mode()
) WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY plaid_system_settings_admin_delete ON plaid_system_settings FOR DELETE USING (
    is_platform_admin_mode()
);

-- 2. Per-workspace Plaid permissions & quota (admin-managed)
CREATE TABLE workspace_plaid_quotas (
    workspace_id        UUID PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    plaid_enabled       BOOLEAN NOT NULL DEFAULT FALSE,
    max_allowed_items   INT NOT NULL DEFAULT 0 CHECK (max_allowed_items >= 0),
    updated_by_admin_id UUID REFERENCES platform_users(user_id) ON DELETE SET NULL,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE workspace_plaid_quotas ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace_plaid_quotas FORCE ROW LEVEL SECURITY;

CREATE POLICY workspace_plaid_quotas_select ON workspace_plaid_quotas FOR SELECT USING (
    is_platform_admin_mode()
    OR (
        (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
);
CREATE POLICY workspace_plaid_quotas_admin_insert ON workspace_plaid_quotas FOR INSERT WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY workspace_plaid_quotas_admin_update ON workspace_plaid_quotas FOR UPDATE USING (
    is_platform_admin_mode()
) WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY workspace_plaid_quotas_admin_delete ON workspace_plaid_quotas FOR DELETE USING (
    is_platform_admin_mode()
);

-- 3. Connected Plaid Items (one row per linked institution login).
-- workspace_id is nullable ON DELETE SET NULL so deleting a workspace never decrements
-- lifetime_items_created (Plaid /item/remove does not refund Trial slots).
CREATE TABLE plaid_items (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id           UUID REFERENCES workspaces(id) ON DELETE SET NULL,
    connected_by_user_id   UUID,
    plaid_item_id          TEXT NOT NULL UNIQUE,
    access_token_encrypted TEXT NOT NULL,
    institution_id         TEXT NOT NULL,
    institution_name       TEXT NOT NULL,
    status                 TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'login_required', 'revoked', 'removed')),
    sync_cursor            TEXT,
    last_synced_at         TIMESTAMPTZ,
    last_sync_status       VARCHAR(32) NOT NULL DEFAULT 'PENDING',
    last_sync_error        TEXT,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    removed_at             TIMESTAMPTZ
);

CREATE INDEX idx_plaid_items_workspace_status ON plaid_items(workspace_id, status);

ALTER TABLE plaid_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE plaid_items FORCE ROW LEVEL SECURITY;

CREATE POLICY plaid_items_isolation ON plaid_items FOR ALL USING (
    is_platform_admin_mode()
    OR (
        workspace_id IS NOT NULL
        AND (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
) WITH CHECK (
    is_platform_admin_mode()
    OR (
        workspace_id IS NOT NULL
        AND (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
);

-- 4. Individual accounts under a Plaid Item
CREATE TABLE plaid_accounts (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id      UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    plaid_item_id     UUID NOT NULL REFERENCES plaid_items(id) ON DELETE CASCADE,
    budget_account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    plaid_account_id  TEXT NOT NULL UNIQUE,
    name              TEXT NOT NULL,
    mask              TEXT,
    account_type      TEXT NOT NULL,
    account_subtype   TEXT NOT NULL,
    current_balance   NUMERIC(14, 2),
    available_balance NUMERIC(14, 2),
    iso_currency_code TEXT NOT NULL DEFAULT 'USD',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_plaid_accounts_item ON plaid_accounts(plaid_item_id);
CREATE UNIQUE INDEX idx_plaid_accounts_budget_account
    ON plaid_accounts(budget_account_id)
    WHERE budget_account_id IS NOT NULL;

ALTER TABLE plaid_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE plaid_accounts FORCE ROW LEVEL SECURITY;

CREATE POLICY plaid_accounts_isolation ON plaid_accounts FOR ALL USING (
    is_platform_admin_mode()
    OR (
        (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
) WITH CHECK (
    is_platform_admin_mode()
    OR (
        (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
);

-- 5. Transaction extensions for synthetic Venmo pass-through transfers and Plaid PFC metadata
ALTER TABLE transactions
    ADD COLUMN IF NOT EXISTS is_synthetic_transfer BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS plaid_personal_finance_category TEXT;

-- 6. Preserve lifetime_items_created when a workspace is deleted
CREATE OR REPLACE FUNCTION mark_plaid_items_removed_on_workspace_delete() RETURNS TRIGGER AS $$
DECLARE
    prev_mode TEXT;
BEGIN
    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        UPDATE plaid_items
        SET workspace_id = NULL,
            status = 'removed',
            removed_at = COALESCE(removed_at, NOW()),
            access_token_encrypted = ''
        WHERE workspace_id = OLD.id;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
    RETURN OLD;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DROP TRIGGER IF EXISTS trg_mark_plaid_items_removed_on_workspace_delete ON workspaces;
CREATE TRIGGER trg_mark_plaid_items_removed_on_workspace_delete
BEFORE DELETE ON workspaces
FOR EACH ROW EXECUTE FUNCTION mark_plaid_items_removed_on_workspace_delete();

-- 7. Narrow SECURITY DEFINER helpers for global quota checks, webhooks, and admin management
CREATE OR REPLACE FUNCTION plaid_global_item_counts()
RETURNS TABLE (
    active_items_count INT,
    lifetime_items_created INT
) AS $$
DECLARE
    prev_mode TEXT;
BEGIN
    IF current_app_user_id() IS NULL AND NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'authentication_required';
    END IF;

    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        RETURN QUERY
        SELECT
            COALESCE(COUNT(*) FILTER (WHERE status IN ('active', 'login_required')), 0)::INT,
            COALESCE(COUNT(*), 0)::INT
        FROM plaid_items;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION plaid_lookup_item_for_webhook(p_plaid_item_id TEXT)
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    user_id UUID,
    status TEXT,
    plaid_enabled BOOLEAN
) AS $$
DECLARE
    prev_mode TEXT;
BEGIN
    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        RETURN QUERY
        SELECT
            pi.id,
            pi.workspace_id,
            COALESCE(
                pi.connected_by_user_id,
                (
                    SELECT pwm.user_id
                    FROM platform_workspace_members pwm
                    WHERE pwm.workspace_id = pi.workspace_id
                    ORDER BY (pwm.role = 'owner') DESC, pwm.user_id ASC
                    LIMIT 1
                )
            ) AS user_id,
            pi.status,
            COALESCE(q.plaid_enabled, FALSE) AS plaid_enabled
        FROM plaid_items pi
        LEFT JOIN workspace_plaid_quotas q ON q.workspace_id = pi.workspace_id
        WHERE pi.plaid_item_id = p_plaid_item_id
          AND pi.workspace_id IS NOT NULL
        LIMIT 1;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION plaid_set_item_status_from_webhook(
    p_plaid_item_id TEXT,
    p_status TEXT,
    p_error TEXT
) RETURNS BOOLEAN AS $$
DECLARE
    updated_count INT := 0;
    prev_mode TEXT;
BEGIN
    IF p_status NOT IN ('login_required', 'revoked') THEN
        RAISE EXCEPTION 'invalid_webhook_item_status';
    END IF;

    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        UPDATE plaid_items
        SET status = p_status,
            last_sync_status = 'ERROR',
            last_sync_error = NULLIF(TRIM(p_error), '')
        WHERE plaid_item_id = p_plaid_item_id
          AND status <> 'removed';

        GET DIAGNOSTICS updated_count = ROW_COUNT;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
    RETURN updated_count > 0;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION admin_plaid_list_items()
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    plaid_item_id TEXT,
    institution_id TEXT,
    institution_name TEXT,
    status TEXT,
    last_synced_at TIMESTAMPTZ,
    last_sync_status VARCHAR(32),
    last_sync_error TEXT,
    created_at TIMESTAMPTZ,
    removed_at TIMESTAMPTZ
) AS $$
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    RETURN QUERY
    SELECT
        pi.id,
        pi.workspace_id,
        pi.plaid_item_id,
        pi.institution_id,
        pi.institution_name,
        pi.status,
        pi.last_synced_at,
        pi.last_sync_status,
        pi.last_sync_error,
        pi.created_at,
        pi.removed_at
    FROM plaid_items pi
    ORDER BY pi.created_at DESC;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION admin_plaid_get_item_for_revoke(p_item_id UUID)
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    plaid_item_id TEXT,
    access_token_encrypted TEXT,
    status TEXT
) AS $$
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    RETURN QUERY
    SELECT
        pi.id,
        pi.workspace_id,
        pi.plaid_item_id,
        pi.access_token_encrypted,
        pi.status
    FROM plaid_items pi
    WHERE pi.id = p_item_id
    LIMIT 1;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION admin_plaid_mark_item_removed(p_item_id UUID)
RETURNS BOOLEAN AS $$
DECLARE
    updated_count INT := 0;
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    UPDATE plaid_accounts
    SET budget_account_id = NULL,
        updated_at = NOW()
    WHERE plaid_item_id = p_item_id;

    UPDATE plaid_items
    SET status = 'removed',
        removed_at = COALESCE(removed_at, NOW()),
        access_token_encrypted = ''
    WHERE id = p_item_id;

    GET DIAGNOSTICS updated_count = ROW_COUNT;
    RETURN updated_count > 0;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON plaid_system_settings, workspace_plaid_quotas, plaid_items, plaid_accounts TO budget_app_user;
        GRANT EXECUTE ON FUNCTION
            mark_plaid_items_removed_on_workspace_delete(),
            plaid_global_item_counts(),
            plaid_lookup_item_for_webhook(TEXT),
            plaid_set_item_status_from_webhook(TEXT, TEXT, TEXT),
            admin_plaid_list_items(),
            admin_plaid_get_item_for_revoke(UUID),
            admin_plaid_mark_item_removed(UUID)
        TO budget_app_user;
    END IF;
END
$$;
