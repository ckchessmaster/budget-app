-- Support rule-based manual transfer / ignore marking on transactions and categorization rules.

ALTER TABLE transactions
    ADD COLUMN IF NOT EXISTS is_manual_transfer BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE transactions
    DROP COLUMN IF EXISTS is_transfer,
    ADD COLUMN is_transfer BOOLEAN GENERATED ALWAYS AS (
        transfer_linked_transaction_id IS NOT NULL OR is_manual_transfer
    ) STORED;

ALTER TABLE categorization_rules
    ADD COLUMN IF NOT EXISTS mark_as_transfer BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE categorization_rules
    DROP CONSTRAINT IF EXISTS categorization_rules_target_chk,
    ADD CONSTRAINT categorization_rules_target_chk CHECK (
        (
            NOT mark_as_transfer
            AND NOT (category_id IS NOT NULL AND planned_income_name IS NOT NULL AND planned_income_name <> '')
        )
        OR (
            mark_as_transfer
            AND category_id IS NULL
            AND (planned_income_name IS NULL OR planned_income_name = '')
        )
    );
