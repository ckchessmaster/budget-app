-- Raise the receipt vision timeout ceiling from 180s (3m) to 300s (5m) so a
-- slow local vision model (e.g. CPU vision prefill on a large image) is not
-- silently cut off. The extractor clamps to 300s, the vision phase budget is
-- 305s, and ParseReceiptActivity's StartToCloseTimeout is 7m to leave room for
-- the local OCR fallback.

ALTER TABLE receipt_vision_settings
    DROP CONSTRAINT IF EXISTS receipt_vision_settings_timeout_seconds_check;

ALTER TABLE receipt_vision_settings
    ADD CONSTRAINT receipt_vision_settings_timeout_seconds_check
    CHECK (timeout_seconds BETWEEN 5 AND 300);