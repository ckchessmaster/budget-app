DROP FUNCTION IF EXISTS admin_stripe_apply_balance(UUID, NUMERIC, TIMESTAMPTZ);
DROP FUNCTION IF EXISTS stripe_apply_balance_from_webhook(TEXT, NUMERIC, TIMESTAMPTZ);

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

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT EXECUTE ON FUNCTION
            admin_stripe_list_accounts(),
            stripe_global_institution_counts()
        TO budget_app_user;
    END IF;
END
$$;

ALTER TABLE stripe_fc_accounts
    DROP COLUMN IF EXISTS last_balance_refreshed_at,
    DROP COLUMN IF EXISTS last_balance_as_of,
    DROP COLUMN IF EXISTS last_known_balance;
