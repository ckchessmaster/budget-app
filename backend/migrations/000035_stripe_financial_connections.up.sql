-- Stripe Financial Connections integration: per-workspace quotas, customer mapping,
-- linked accounts, and RLS / SECURITY DEFINER helpers.

-- 1. Per-workspace Stripe permissions & quota (admin-managed)
CREATE TABLE workspace_stripe_quotas (
    workspace_id           UUID PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    stripe_enabled         BOOLEAN NOT NULL DEFAULT FALSE,
    stripe_max_connections INT NOT NULL DEFAULT 1 CHECK (stripe_max_connections >= 0),
    updated_by_admin_id    UUID REFERENCES platform_users(user_id) ON DELETE SET NULL,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE workspace_stripe_quotas ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace_stripe_quotas FORCE ROW LEVEL SECURITY;

CREATE POLICY workspace_stripe_quotas_select ON workspace_stripe_quotas FOR SELECT USING (
    is_platform_admin_mode()
    OR (
        (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
);
CREATE POLICY workspace_stripe_quotas_admin_insert ON workspace_stripe_quotas FOR INSERT WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY workspace_stripe_quotas_admin_update ON workspace_stripe_quotas FOR UPDATE USING (
    is_platform_admin_mode()
) WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY workspace_stripe_quotas_admin_delete ON workspace_stripe_quotas FOR DELETE USING (
    is_platform_admin_mode()
);

-- 2. Per-workspace Stripe Customer mapping (workspace-scoped, 1:1)
CREATE TABLE workspace_stripe_customers (
    workspace_id       UUID PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    stripe_customer_id TEXT NOT NULL UNIQUE,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE workspace_stripe_customers ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace_stripe_customers FORCE ROW LEVEL SECURITY;

CREATE POLICY workspace_stripe_customers_isolation ON workspace_stripe_customers FOR ALL USING (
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

-- 3. Linked Stripe Financial Connections accounts (fca_...)
CREATE TABLE stripe_fc_accounts (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id            UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    connected_by_user_id    UUID,
    budget_account_id       UUID REFERENCES accounts(id) ON DELETE SET NULL,
    stripe_account_id       TEXT NOT NULL UNIQUE,
    institution_name        TEXT NOT NULL,
    display_name            TEXT NOT NULL,
    last4                   TEXT,
    category                TEXT NOT NULL,
    subcategory             TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'upcoming_deactivation', 'deactivated', 'disconnected', 'removed')),
    subscribed_transactions BOOLEAN NOT NULL DEFAULT FALSE,
    last_refresh_id         TEXT,
    last_synced_at          TIMESTAMPTZ,
    last_sync_status        VARCHAR(32) NOT NULL DEFAULT 'PENDING',
    last_sync_error         TEXT,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    removed_at              TIMESTAMPTZ
);

CREATE INDEX idx_stripe_fc_accounts_workspace_status ON stripe_fc_accounts(workspace_id, status);
CREATE UNIQUE INDEX idx_stripe_fc_accounts_budget_account
    ON stripe_fc_accounts(budget_account_id)
    WHERE budget_account_id IS NOT NULL;

ALTER TABLE stripe_fc_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE stripe_fc_accounts FORCE ROW LEVEL SECURITY;

CREATE POLICY stripe_fc_accounts_isolation ON stripe_fc_accounts FOR ALL USING (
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

-- 4. Narrow SECURITY DEFINER helpers for global counts, webhooks, and admin management
CREATE OR REPLACE FUNCTION stripe_global_institution_counts()
RETURNS TABLE (
    active_institutions_count INT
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
            COALESCE(COUNT(DISTINCT (workspace_id, LOWER(TRIM(institution_name)))), 0)::INT
        FROM stripe_fc_accounts
        WHERE status IN ('active', 'upcoming_deactivation', 'deactivated');
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION stripe_lookup_account_for_webhook(p_stripe_account_id TEXT)
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    user_id UUID,
    status TEXT,
    stripe_enabled BOOLEAN
) AS $$
DECLARE
    prev_mode TEXT;
BEGIN
    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        RETURN QUERY
        SELECT
            sa.id,
            sa.workspace_id,
            COALESCE(
                sa.connected_by_user_id,
                (
                    SELECT pwm.user_id
                    FROM platform_workspace_members pwm
                    WHERE pwm.workspace_id = sa.workspace_id
                    ORDER BY (pwm.role = 'owner') DESC, pwm.user_id ASC
                    LIMIT 1
                )
            ) AS user_id,
            sa.status,
            COALESCE(q.stripe_enabled, FALSE) AS stripe_enabled
        FROM stripe_fc_accounts sa
        LEFT JOIN workspace_stripe_quotas q ON q.workspace_id = sa.workspace_id
        WHERE sa.stripe_account_id = p_stripe_account_id
        LIMIT 1;
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION stripe_set_account_status_from_webhook(
    p_stripe_account_id TEXT,
    p_status TEXT,
    p_error TEXT
) RETURNS BOOLEAN AS $$
DECLARE
    updated_count INT := 0;
    prev_mode TEXT;
BEGIN
    IF p_status NOT IN ('active', 'upcoming_deactivation', 'deactivated', 'disconnected') THEN
        RAISE EXCEPTION 'invalid_webhook_stripe_account_status';
    END IF;

    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        UPDATE stripe_fc_accounts
        SET status = p_status,
            last_sync_status = CASE WHEN p_status IN ('deactivated', 'disconnected') THEN 'ERROR' ELSE last_sync_status END,
            last_sync_error = COALESCE(NULLIF(TRIM(p_error), ''), last_sync_error),
            updated_at = NOW()
        WHERE stripe_account_id = p_stripe_account_id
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

CREATE OR REPLACE FUNCTION admin_stripe_list_accounts()
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    stripe_account_id TEXT,
    institution_name TEXT,
    display_name TEXT,
    last4 TEXT,
    category TEXT,
    subcategory TEXT,
    status TEXT,
    subscribed_transactions BOOLEAN,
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
        sa.id,
        sa.workspace_id,
        sa.stripe_account_id,
        sa.institution_name,
        sa.display_name,
        sa.last4,
        sa.category,
        sa.subcategory,
        sa.status,
        sa.subscribed_transactions,
        sa.last_synced_at,
        sa.last_sync_status,
        sa.last_sync_error,
        sa.created_at,
        sa.removed_at
    FROM stripe_fc_accounts sa
    ORDER BY sa.created_at DESC;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION admin_stripe_get_account_for_disconnect(p_account_id UUID)
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    stripe_account_id TEXT,
    status TEXT
) AS $$
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    RETURN QUERY
    SELECT
        sa.id,
        sa.workspace_id,
        sa.stripe_account_id,
        sa.status
    FROM stripe_fc_accounts sa
    WHERE sa.id = p_account_id
    LIMIT 1;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION admin_stripe_mark_account_removed(p_account_id UUID)
RETURNS BOOLEAN AS $$
DECLARE
    updated_count INT := 0;
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    UPDATE stripe_fc_accounts
    SET budget_account_id = NULL,
        status = 'removed',
        subscribed_transactions = FALSE,
        removed_at = COALESCE(removed_at, NOW()),
        updated_at = NOW()
    WHERE id = p_account_id;

    GET DIAGNOSTICS updated_count = ROW_COUNT;
    RETURN updated_count > 0;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON workspace_stripe_quotas, workspace_stripe_customers, stripe_fc_accounts TO budget_app_user;
        GRANT EXECUTE ON FUNCTION
            stripe_global_institution_counts(),
            stripe_lookup_account_for_webhook(TEXT),
            stripe_set_account_status_from_webhook(TEXT, TEXT, TEXT),
            admin_stripe_list_accounts(),
            admin_stripe_get_account_for_disconnect(UUID),
            admin_stripe_mark_account_removed(UUID)
        TO budget_app_user;
    END IF;
END
$$;
