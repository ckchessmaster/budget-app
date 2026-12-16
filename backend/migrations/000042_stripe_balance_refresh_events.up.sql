-- Track billable Stripe Financial Connections balance refreshes ($0.10/refresh)
-- and expose platform-admin monthly usage & 6-month cost history.

CREATE TABLE stripe_balance_refresh_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id      UUID REFERENCES workspaces(id) ON DELETE SET NULL,
    stripe_account_id UUID REFERENCES stripe_fc_accounts(id) ON DELETE SET NULL,
    stripe_fca_id     TEXT NOT NULL,
    institution_name  TEXT NOT NULL DEFAULT '',
    source            VARCHAR(32) NOT NULL CHECK (source IN ('admin', 'month_end', 'initial_link')),
    unit_cost_cents   INT NOT NULL DEFAULT 10,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_stripe_balance_refresh_events_created_at
    ON stripe_balance_refresh_events(created_at DESC);
CREATE INDEX idx_stripe_balance_refresh_events_workspace_created
    ON stripe_balance_refresh_events(workspace_id, created_at DESC);

ALTER TABLE stripe_balance_refresh_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE stripe_balance_refresh_events FORCE ROW LEVEL SECURITY;

CREATE POLICY stripe_balance_refresh_events_select ON stripe_balance_refresh_events FOR SELECT USING (
    is_platform_admin_mode()
    OR (
        workspace_id IS NOT NULL
        AND (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
);

CREATE POLICY stripe_balance_refresh_events_insert ON stripe_balance_refresh_events FOR INSERT WITH CHECK (
    is_platform_admin_mode()
    OR (
        workspace_id IS NOT NULL
        AND (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
        AND workspace_id IN (SELECT id FROM workspaces)
    )
);

CREATE OR REPLACE FUNCTION admin_stripe_refresh_counts_current_month()
RETURNS TABLE (
    workspace_id UUID,
    refresh_count INT
) AS $$
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    RETURN QUERY
    SELECT
        e.workspace_id,
        COUNT(*)::INT AS refresh_count
    FROM stripe_balance_refresh_events e
    WHERE e.workspace_id IS NOT NULL
      AND e.created_at >= (date_trunc('month', NOW() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
    GROUP BY e.workspace_id;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

CREATE OR REPLACE FUNCTION admin_stripe_monthly_usage_history(p_months INT DEFAULT 6)
RETURNS TABLE (
    year_month DATE,
    active_institutions_count INT,
    balance_refresh_count INT,
    refresh_cost_cents INT
) AS $$
DECLARE
    v_current_month DATE;
    v_months INT;
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    v_months := GREATEST(COALESCE(p_months, 6), 1);
    v_current_month := date_trunc('month', NOW() AT TIME ZONE 'UTC')::DATE;

    RETURN QUERY
    WITH months AS (
        SELECT gs::DATE AS m_date
        FROM generate_series(
            v_current_month - ((v_months - 1) * INTERVAL '1 month'),
            v_current_month,
            INTERVAL '1 month'
        ) AS gs
    ),
    month_bounds AS (
        SELECT
            m.m_date,
            (m.m_date::TIMESTAMP AT TIME ZONE 'UTC') AS m_start,
            ((m.m_date + INTERVAL '1 month')::TIMESTAMP AT TIME ZONE 'UTC') AS m_end
        FROM months m
    )
    SELECT
        mb.m_date AS year_month,
        CASE
            WHEN mb.m_date = v_current_month THEN (
                SELECT COALESCE(COUNT(DISTINCT (sa.workspace_id, LOWER(TRIM(sa.institution_name)))), 0)::INT
                FROM stripe_fc_accounts sa
                WHERE sa.status IN ('active', 'upcoming_deactivation')
            )
            ELSE (
                SELECT COALESCE(COUNT(DISTINCT (sa.workspace_id, LOWER(TRIM(sa.institution_name)))), 0)::INT
                FROM stripe_fc_accounts sa
                WHERE sa.created_at < mb.m_end
                  AND (sa.removed_at IS NULL OR sa.removed_at >= mb.m_start)
                  AND (
                      sa.status IN ('active', 'upcoming_deactivation')
                      OR (sa.removed_at IS NOT NULL AND sa.removed_at >= mb.m_start)
                  )
            )
        END AS active_institutions_count,
        COALESCE((
            SELECT COUNT(*)::INT
            FROM stripe_balance_refresh_events e
            WHERE e.created_at >= mb.m_start
              AND e.created_at < mb.m_end
        ), 0)::INT AS balance_refresh_count,
        COALESCE((
            SELECT SUM(e.unit_cost_cents)::INT
            FROM stripe_balance_refresh_events e
            WHERE e.created_at >= mb.m_start
              AND e.created_at < mb.m_end
        ), 0)::INT AS refresh_cost_cents
    FROM month_bounds mb
    ORDER BY mb.m_date DESC;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT EXECUTE ON FUNCTION
            admin_stripe_refresh_counts_current_month(),
            admin_stripe_monthly_usage_history(INT)
        TO budget_app_user;
    END IF;
END
$$;
