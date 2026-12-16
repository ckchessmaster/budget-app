-- Stripe Financial Connections balance refresh tracking, authoritative balance anchors,
-- and exclusion of deactivated accounts from active institution quota/cost counts.

ALTER TABLE stripe_fc_accounts
    ADD COLUMN IF NOT EXISTS last_known_balance NUMERIC(14,2),
    ADD COLUMN IF NOT EXISTS last_balance_as_of TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_balance_refreshed_at TIMESTAMPTZ;

-- Exclude 'deactivated' accounts from active institution counts & estimated monthly cost.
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
        WHERE status IN ('active', 'upcoming_deactivation');
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

-- Recreate admin_stripe_list_accounts() to include balance snapshot columns.
DROP FUNCTION IF EXISTS admin_stripe_list_accounts();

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
    last_known_balance NUMERIC(14,2),
    last_balance_as_of TIMESTAMPTZ,
    last_balance_refreshed_at TIMESTAMPTZ,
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
        sa.last_known_balance,
        sa.last_balance_as_of,
        sa.last_balance_refreshed_at,
        sa.created_at,
        sa.removed_at
    FROM stripe_fc_accounts sa
    ORDER BY sa.created_at DESC;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

-- Atomically apply a Stripe balance snapshot from a webhook (no user session).
CREATE OR REPLACE FUNCTION stripe_apply_balance_from_webhook(
    p_stripe_account_id TEXT,
    p_balance NUMERIC,
    p_as_of TIMESTAMPTZ
) RETURNS BOOLEAN AS $$
DECLARE
    v_ws_id UUID;
    v_budget_acct_id UUID;
    v_effective_as_of TIMESTAMPTZ;
    prev_mode TEXT;
BEGIN
    v_effective_as_of := COALESCE(p_as_of, NOW());
    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);

        UPDATE stripe_fc_accounts
        SET last_known_balance = p_balance,
            last_balance_as_of = v_effective_as_of,
            last_balance_refreshed_at = NOW(),
            updated_at = NOW()
        WHERE stripe_account_id = p_stripe_account_id
          AND status <> 'removed'
        RETURNING workspace_id, budget_account_id INTO v_ws_id, v_budget_acct_id;

        IF NOT FOUND THEN
            PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
            RETURN FALSE;
        END IF;

        IF v_budget_acct_id IS NOT NULL THEN
            UPDATE accounts
            SET current_balance = p_balance,
                updated_at = NOW()
            WHERE id = v_budget_acct_id
              AND workspace_id = v_ws_id;
        END IF;

        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.platform_admin_mode', COALESCE(prev_mode, ''), true);
        RAISE;
    END;

    RETURN TRUE;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

-- Platform-admin-gated equivalent for synchronous on-demand balance refresh results.
CREATE OR REPLACE FUNCTION admin_stripe_apply_balance(
    p_account_id UUID,
    p_balance NUMERIC,
    p_as_of TIMESTAMPTZ
) RETURNS BOOLEAN AS $$
DECLARE
    v_ws_id UUID;
    v_budget_acct_id UUID;
    v_effective_as_of TIMESTAMPTZ;
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    v_effective_as_of := COALESCE(p_as_of, NOW());

    UPDATE stripe_fc_accounts
    SET last_known_balance = p_balance,
        last_balance_as_of = v_effective_as_of,
        last_balance_refreshed_at = NOW(),
        updated_at = NOW()
    WHERE id = p_account_id
      AND status <> 'removed'
    RETURNING workspace_id, budget_account_id INTO v_ws_id, v_budget_acct_id;

    IF NOT FOUND THEN
        RETURN FALSE;
    END IF;

    IF v_budget_acct_id IS NOT NULL THEN
        UPDATE accounts
        SET current_balance = p_balance,
            updated_at = NOW()
        WHERE id = v_budget_acct_id
          AND workspace_id = v_ws_id;
    END IF;

    RETURN TRUE;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT EXECUTE ON FUNCTION
            admin_stripe_list_accounts(),
            stripe_apply_balance_from_webhook(TEXT, NUMERIC, TIMESTAMPTZ),
            admin_stripe_apply_balance(UUID, NUMERIC, TIMESTAMPTZ)
        TO budget_app_user;
    END IF;
END
$$;
