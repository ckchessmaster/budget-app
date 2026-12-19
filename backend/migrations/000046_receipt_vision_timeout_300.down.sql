-- Restore the 180s ceiling. Clamp any row saved under the 300s allowance so
-- the tighter constraint can be re-added.

UPDATE receipt_vision_settings
SET timeout_seconds = 180
WHERE timeout_seconds > 180;

ALTER TABLE receipt_vision_settings
    DROP CONSTRAINT IF EXISTS receipt_vision_settings_timeout_seconds_check;

ALTER TABLE receipt_vision_settings
    ADD CONSTRAINT receipt_vision_settings_timeout_seconds_check
    CHECK (timeout_seconds BETWEEN 5 AND 180);