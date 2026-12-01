ALTER TABLE workspace_settings
    ADD COLUMN IF NOT EXISTS gmail_verification_link TEXT;
