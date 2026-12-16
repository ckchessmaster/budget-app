DELETE FROM categorization_rules WHERE mark_as_transfer = TRUE;

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_target_chk,
    ADD CONSTRAINT categorization_rules_target_chk CHECK (
        NOT (category_id IS NOT NULL AND planned_income_name IS NOT NULL AND planned_income_name <> '')
    );

ALTER TABLE categorization_rules
    DROP COLUMN IF EXISTS mark_as_transfer;

ALTER TABLE transactions
    DROP COLUMN IF EXISTS is_transfer,
    ADD COLUMN is_transfer BOOLEAN GENERATED ALWAYS AS (
        transfer_linked_transaction_id IS NOT NULL
    ) STORED;

ALTER TABLE transactions
    DROP COLUMN IF EXISTS is_manual_transfer;
