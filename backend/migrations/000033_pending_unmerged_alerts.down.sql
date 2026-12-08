DELETE FROM notification_cooldowns WHERE trigger_type = 'PENDING_UNMERGED';

ALTER TABLE notification_cooldowns
    DROP CONSTRAINT IF EXISTS notification_cooldowns_trigger_type_check;

ALTER TABLE notification_cooldowns
    ADD CONSTRAINT notification_cooldowns_trigger_type_check
    CHECK (trigger_type IN ('SPENDING_VELOCITY', 'STATEMENT_DUE', 'SYNC_WARNING', 'RECEIPT_ORPHANED'));

DROP TABLE IF EXISTS pending_unmerged_alerts;