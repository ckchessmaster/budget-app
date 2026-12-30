ALTER TABLE platform_invitations
    ADD COLUMN IF NOT EXISTS authentik_invitation_pk TEXT,
    ADD COLUMN IF NOT EXISTS enrolling_email VARCHAR(255);

CREATE INDEX IF NOT EXISTS idx_platform_invitations_enrolling_email_active
    ON platform_invitations (LOWER(enrolling_email))
    WHERE status = 'ACTIVE' AND enrolling_email IS NOT NULL;

ALTER TABLE workspace_invitations
    ADD COLUMN IF NOT EXISTS authentik_invitation_pk TEXT;
