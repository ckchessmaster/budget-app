-- Pending transaction reconciliation alerts: records pending bank transactions that were
-- dropped or pruned without merging into a posted row, so the UI can surface an actionable
-- banner and EvaluateNotificationsActivity can send one grouped Web Push per 24h window.

CREATE TABLE IF NOT EXISTS pending_unmerged_alerts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    account_id UUID REFERENCES accounts(id) ON DELETE SET NULL,
    transaction_id UUID REFERENCES transactions(id) ON DELETE SET NULL,
    provider VARCHAR(16) NOT NULL CHECK (provider IN ('SIMPLEFIN', 'PLAID')),
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('DROPPED', 'PRUNED')),
    merchant_name TEXT NOT NULL,
    amount NUMERIC(12, 2) NOT NULL,
    transaction_date DATE NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    notified_at TIMESTAMPTZ,
    dismissed_at TIMESTAMPTZ
);

-- Flagging a dropped pending row is idempotent across sync retries: at most one open
-- DROPPED alert per transaction. PRUNED alerts reference a deleted row (transaction_id is
-- NULL) and are informational only.
CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_unmerged_alerts_open_dropped
    ON pending_unmerged_alerts (workspace_id, transaction_id)
    WHERE transaction_id IS NOT NULL AND kind = 'DROPPED' AND dismissed_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_pending_unmerged_alerts_ws_active
    ON pending_unmerged_alerts (workspace_id, created_at DESC)
    WHERE dismissed_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_pending_unmerged_alerts_unnotified
    ON pending_unmerged_alerts (workspace_id)
    WHERE notified_at IS NULL AND dismissed_at IS NULL;

ALTER TABLE pending_unmerged_alerts ENABLE ROW LEVEL SECURITY;
ALTER TABLE pending_unmerged_alerts FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS pending_unmerged_alerts_isolation ON pending_unmerged_alerts;
CREATE POLICY pending_unmerged_alerts_isolation ON pending_unmerged_alerts
    FOR ALL
    USING (
        is_platform_admin_mode()
        OR (
            (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
            AND workspace_id IN (SELECT id FROM workspaces)
        )
    )
    WITH CHECK (
        is_platform_admin_mode()
        OR (
            (current_app_workspace_id() IS NULL OR workspace_id = current_app_workspace_id())
            AND workspace_id IN (SELECT id FROM workspaces)
        )
    );

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON pending_unmerged_alerts TO budget_app_user;
    END IF;
END
$$;

-- Allow the grouped pending-unmerged Web Push trigger to use the 24h cooldown window.
ALTER TABLE notification_cooldowns
    DROP CONSTRAINT IF EXISTS notification_cooldowns_trigger_type_check;

ALTER TABLE notification_cooldowns
    ADD CONSTRAINT notification_cooldowns_trigger_type_check
    CHECK (trigger_type IN ('SPENDING_VELOCITY', 'STATEMENT_DUE', 'SYNC_WARNING', 'RECEIPT_ORPHANED', 'PENDING_UNMERGED'));