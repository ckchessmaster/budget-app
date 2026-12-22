-- Privacy.com virtual card integration: connections, cards, webhook events,
-- transactions, RLS / SECURITY DEFINER webhook lookup, and optional MCC rule columns.

-- 1. Per-workspace Privacy.com connection (workspace-owned API key)
CREATE TABLE privacy_connections (
    id                       UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id             UUID NOT NULL UNIQUE REFERENCES workspaces(id) ON DELETE CASCADE,
    encrypted_api_key        BYTEA NOT NULL,
    encrypted_webhook_secret BYTEA,
    connected_by_user_id     UUID,
    is_enabled               BOOLEAN NOT NULL DEFAULT TRUE,
    show_declined_in_catchup BOOLEAN NOT NULL DEFAULT TRUE,
    clearing_account_id      UUID REFERENCES accounts(id) ON DELETE SET NULL,
    last_synced_at           TIMESTAMPTZ,
    last_sync_status         VARCHAR(32) NOT NULL DEFAULT 'PENDING',
    last_sync_error          TEXT,
    sync_cursor_begin        DATE,
    created_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at               TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE privacy_connections ENABLE ROW LEVEL SECURITY;
ALTER TABLE privacy_connections FORCE ROW LEVEL SECURITY;

CREATE POLICY privacy_connections_isolation ON privacy_connections FOR ALL USING (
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

-- 2. Synced / created Privacy.com virtual cards
CREATE TABLE privacy_cards (
    id                       UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id             UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    card_token               TEXT NOT NULL UNIQUE,
    last_four                VARCHAR(4) NOT NULL DEFAULT '',
    memo                     TEXT NOT NULL DEFAULT '',
    hostname                 TEXT NOT NULL DEFAULT '',
    card_type                VARCHAR(32) NOT NULL DEFAULT 'MERCHANT_LOCKED',
    state                    VARCHAR(32) NOT NULL DEFAULT 'OPEN',
    spend_limit_cents        BIGINT NOT NULL DEFAULT 0,
    spend_limit_duration     VARCHAR(32) NOT NULL DEFAULT 'FOREVER',
    category_id              UUID REFERENCES categories(id) ON DELETE SET NULL,
    sync_envelope_limit      BOOLEAN NOT NULL DEFAULT FALSE,
    auto_pause_when_depleted BOOLEAN NOT NULL DEFAULT FALSE,
    paused_by_app            BOOLEAN NOT NULL DEFAULT FALSE,
    created_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at               TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_privacy_cards_workspace_state ON privacy_cards(workspace_id, state);
CREATE INDEX idx_privacy_cards_category_id
    ON privacy_cards(category_id)
    WHERE category_id IS NOT NULL;

ALTER TABLE privacy_cards ENABLE ROW LEVEL SECURITY;
ALTER TABLE privacy_cards FORCE ROW LEVEL SECURITY;

CREATE POLICY privacy_cards_isolation ON privacy_cards FOR ALL USING (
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

-- 3. Idempotent inbound webhook queue
CREATE TABLE privacy_webhook_events (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    event_key        TEXT NOT NULL UNIQUE,
    event_type       VARCHAR(64) NOT NULL,
    payload          JSONB NOT NULL,
    processed_at     TIMESTAMPTZ,
    processing_error TEXT,
    received_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_privacy_webhook_events_workspace_unprocessed
    ON privacy_webhook_events(workspace_id, received_at ASC)
    WHERE processed_at IS NULL;

ALTER TABLE privacy_webhook_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE privacy_webhook_events FORCE ROW LEVEL SECURITY;

CREATE POLICY privacy_webhook_events_isolation ON privacy_webhook_events FOR ALL USING (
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

-- 4. Privacy.com virtual card transactions
CREATE TABLE privacy_transactions (
    id                          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id                UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    privacy_tx_token            TEXT NOT NULL UNIQUE,
    card_token                  TEXT NOT NULL REFERENCES privacy_cards(card_token) ON DELETE CASCADE,
    amount_cents                BIGINT NOT NULL,
    settled_amount_cents        BIGINT,
    result                      VARCHAR(32) NOT NULL DEFAULT 'APPROVED',
    status                      VARCHAR(32) NOT NULL DEFAULT 'PENDING',
    merchant_descriptor         TEXT NOT NULL DEFAULT '',
    merchant_mcc                VARCHAR(4),
    transacted_at               TIMESTAMPTZ NOT NULL,
    settled_at                  TIMESTAMPTZ,
    ledger_transaction_id       UUID REFERENCES transactions(id) ON DELETE SET NULL,
    matched_bank_transaction_id UUID REFERENCES transactions(id) ON DELETE SET NULL,
    dismissed_at                TIMESTAMPTZ,
    raw_payload                 JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_privacy_transactions_workspace_status
    ON privacy_transactions(workspace_id, status);
CREATE INDEX idx_privacy_transactions_unmatched
    ON privacy_transactions(workspace_id, transacted_at DESC)
    WHERE matched_bank_transaction_id IS NULL AND result = 'APPROVED' AND status IN ('PENDING', 'SETTLED');
CREATE INDEX idx_privacy_transactions_declined_undismissed
    ON privacy_transactions(workspace_id, transacted_at DESC)
    WHERE result <> 'APPROVED' AND dismissed_at IS NULL;

ALTER TABLE privacy_transactions ENABLE ROW LEVEL SECURITY;
ALTER TABLE privacy_transactions FORCE ROW LEVEL SECURITY;

CREATE POLICY privacy_transactions_isolation ON privacy_transactions FOR ALL USING (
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

-- 5. Schema extensions for optional MCC categorization rules
ALTER TABLE transactions
    ADD COLUMN IF NOT EXISTS merchant_mcc VARCHAR(4);

ALTER TABLE categorization_rules
    ADD COLUMN IF NOT EXISTS mcc_codes TEXT;

ALTER TABLE categorization_rules
    ALTER COLUMN merchant_pattern DROP NOT NULL;

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_match_criteria_chk,
    ADD CONSTRAINT categorization_rules_match_criteria_chk CHECK (
        COALESCE(NULLIF(TRIM(merchant_pattern), ''), '') <> ''
        OR COALESCE(NULLIF(TRIM(mcc_codes), ''), '') <> ''
    );

-- 6. Narrow SECURITY DEFINER helper for unauthenticated webhook verification & scope resolution
CREATE OR REPLACE FUNCTION privacy_lookup_connection_for_webhook(p_workspace_id UUID)
RETURNS TABLE (
    id UUID,
    workspace_id UUID,
    user_id UUID,
    encrypted_webhook_secret BYTEA,
    is_enabled BOOLEAN
) AS $$
DECLARE
    prev_mode TEXT;
BEGIN
    prev_mode := current_setting('app.platform_admin_mode', true);
    BEGIN
        PERFORM set_config('app.platform_admin_mode', 'true', true);
        RETURN QUERY
        SELECT
            pc.id,
            pc.workspace_id,
            COALESCE(
                pc.connected_by_user_id,
                (
                    SELECT pwm.user_id
                    FROM platform_workspace_members pwm
                    WHERE pwm.workspace_id = pc.workspace_id
                    ORDER BY (pwm.role = 'owner') DESC, pwm.user_id ASC
                    LIMIT 1
                )
            ) AS user_id,
            pc.encrypted_webhook_secret,
            pc.is_enabled
        FROM privacy_connections pc
        WHERE pc.workspace_id = p_workspace_id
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
        GRANT ALL PRIVILEGES ON
            privacy_connections,
            privacy_cards,
            privacy_webhook_events,
            privacy_transactions
        TO budget_app_user;
        GRANT EXECUTE ON FUNCTION
            privacy_lookup_connection_for_webhook(UUID)
        TO budget_app_user;
    END IF;
END
$$;
