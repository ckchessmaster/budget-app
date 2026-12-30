DROP INDEX IF EXISTS idx_platform_invitations_enrolling_email_active;

ALTER TABLE platform_invitations
    DROP COLUMN IF EXISTS enrolling_email,
    DROP COLUMN IF EXISTS authentik_invitation_pk;

ALTER TABLE workspace_invitations
    DROP COLUMN IF EXISTS authentik_invitation_pk;
