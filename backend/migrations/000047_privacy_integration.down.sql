DROP FUNCTION IF EXISTS privacy_lookup_connection_for_webhook(UUID);

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_match_criteria_chk;

UPDATE categorization_rules
SET merchant_pattern = ''
WHERE merchant_pattern IS NULL;

ALTER TABLE categorization_rules
    ALTER COLUMN merchant_pattern SET NOT NULL;

ALTER TABLE categorization_rules
    DROP COLUMN IF EXISTS mcc_codes;

ALTER TABLE transactions
    DROP COLUMN IF EXISTS merchant_mcc;

DROP TABLE IF EXISTS privacy_transactions;
DROP TABLE IF EXISTS privacy_webhook_events;
DROP TABLE IF EXISTS privacy_cards;
DROP TABLE IF EXISTS privacy_connections;
