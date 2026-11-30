DROP FUNCTION IF EXISTS admin_plaid_mark_item_removed(UUID);
DROP FUNCTION IF EXISTS admin_plaid_get_item_for_revoke(UUID);
DROP FUNCTION IF EXISTS admin_plaid_list_items();
DROP FUNCTION IF EXISTS plaid_set_item_status_from_webhook(TEXT, TEXT, TEXT);
DROP FUNCTION IF EXISTS plaid_lookup_item_for_webhook(TEXT);
DROP FUNCTION IF EXISTS plaid_global_item_counts();

DROP TRIGGER IF EXISTS trg_mark_plaid_items_removed_on_workspace_delete ON workspaces;
DROP FUNCTION IF EXISTS mark_plaid_items_removed_on_workspace_delete();

ALTER TABLE transactions
    DROP COLUMN IF EXISTS plaid_personal_finance_category,
    DROP COLUMN IF EXISTS is_synthetic_transfer;

DROP TABLE IF EXISTS plaid_accounts;
DROP TABLE IF EXISTS plaid_items;
DROP TABLE IF EXISTS workspace_plaid_quotas;
DROP TABLE IF EXISTS plaid_system_settings;
