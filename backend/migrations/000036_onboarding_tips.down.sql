ALTER TABLE user_preferences
    DROP COLUMN IF EXISTS dismissed_tips,
    DROP COLUMN IF EXISTS tips_disabled;
