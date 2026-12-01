CREATE TABLE pending_external_tombstones (
    workspace_id            UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    external_transaction_id VARCHAR(255) NOT NULL,
    reason                  VARCHAR(32) NOT NULL CHECK (reason IN ('SETTLED', 'MERGED', 'DELETED')),
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, external_transaction_id)
);

ALTER TABLE pending_external_tombstones ENABLE ROW LEVEL SECURITY;
ALTER TABLE pending_external_tombstones FORCE ROW LEVEL SECURITY;

CREATE POLICY pending_external_tombstones_isolation ON pending_external_tombstones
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
        GRANT ALL PRIVILEGES ON pending_external_tombstones TO budget_app_user;
    END IF;
END
$$;

-- Safe one-time backfill of noisy unedited retailer merchant_clean values (never touching rule-applied or custom manual renames).
UPDATE transactions
SET merchant_clean = 'Walmart.com'
WHERE applied_rule_id IS NULL
  AND merchant_raw ~* '^(WALMART(\.COM|[0-9X]{6,})|WAL-?MART.*(BENTONVILLE|8009666546|XXXXXX6546))'
  AND (
      merchant_clean IS NULL
      OR merchant_clean = ''
      OR merchant_clean ~* '^Walmart([0-9x]{4,}|\.com\s+Bentonville|.*(Bentonville|Xxxxxx|8009666546))'
  );

UPDATE transactions
SET merchant_clean = 'Walmart'
WHERE applied_rule_id IS NULL
  AND merchant_raw ~* '^WM\s+SUPERCENTER\b'
  AND (
      merchant_clean IS NULL
      OR merchant_clean = ''
      OR merchant_clean ~* '^Wm\s+Supercenter\b'
  );

UPDATE transactions
SET merchant_clean = 'Amazon'
WHERE applied_rule_id IS NULL
  AND merchant_raw ~* '^(AMAZON|AMZN)\s+(MKTPL|MKTPLACE|MKTP|MARKETPLACE|DIGI|DIGITAL)'
  AND (
      merchant_clean IS NULL
      OR merchant_clean = ''
      OR merchant_clean ~* '^(Amazon|Amzn)\s+(Mktpl|Mktplace|Mktp|Marketplace|Digi|Digital)'
  );

UPDATE transactions
SET merchant_clean = 'Target.com'
WHERE applied_rule_id IS NULL
  AND merchant_raw ~* '^TARGET\.COM\b'
  AND (
      merchant_clean IS NULL
      OR merchant_clean = ''
      OR merchant_clean ~* '^Target\.com\s+'
  );
