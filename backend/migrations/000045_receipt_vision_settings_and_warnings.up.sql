-- Receipt parsing upgrades: global OpenAI-compatible Vision LLM settings
-- (single-row config table, mirroring plaid_system_settings) and persisted
-- per-receipt parser warnings.

-- 1. System-wide receipt vision settings (single-row config table)
CREATE TABLE receipt_vision_settings (
    id                  INT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled             BOOLEAN NOT NULL DEFAULT FALSE,
    base_url            TEXT NOT NULL DEFAULT '',
    model               TEXT NOT NULL DEFAULT '',
    encrypted_api_key   TEXT,
    timeout_seconds     INT NOT NULL DEFAULT 60 CHECK (timeout_seconds BETWEEN 5 AND 180),
    updated_by_admin_id UUID REFERENCES platform_users(user_id) ON DELETE SET NULL,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO receipt_vision_settings (id, enabled, base_url, model, timeout_seconds)
VALUES (1, FALSE, '', '', 60)
ON CONFLICT (id) DO NOTHING;

ALTER TABLE receipt_vision_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE receipt_vision_settings FORCE ROW LEVEL SECURITY;

-- SELECT is open to any authenticated app user so the sync worker (running
-- inside db.WithWorkspaceTx under FORCE RLS) can read the config; writes stay
-- platform-admin-only.
CREATE POLICY receipt_vision_settings_select ON receipt_vision_settings FOR SELECT USING (
    current_app_user_id() IS NOT NULL OR is_platform_admin_mode()
);
CREATE POLICY receipt_vision_settings_admin_insert ON receipt_vision_settings FOR INSERT WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY receipt_vision_settings_admin_update ON receipt_vision_settings FOR UPDATE USING (
    is_platform_admin_mode()
) WITH CHECK (
    is_platform_admin_mode()
);
CREATE POLICY receipt_vision_settings_admin_delete ON receipt_vision_settings FOR DELETE USING (
    is_platform_admin_mode()
);

-- RLS policies gate semantics, but the role still needs table privileges.
-- Deployments provisioned budget_app_user before this table existed have no
-- default privileges covering it, so without this grant the admin endpoints
-- 500 and the worker cannot load the vision config. Guarded so a fresh
-- install (role created after migrations run) still succeeds.
DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT ALL PRIVILEGES ON receipt_vision_settings TO budget_app_user;
    END IF;
END
$$;

-- 2. Persist parser warnings on the receipt so the UI can surface them.
ALTER TABLE receipts ADD COLUMN IF NOT EXISTS parse_warnings TEXT[] NOT NULL DEFAULT '{}';