DROP FUNCTION IF EXISTS admin_stripe_mark_account_removed(UUID);
DROP FUNCTION IF EXISTS admin_stripe_get_account_for_disconnect(UUID);
DROP FUNCTION IF EXISTS admin_stripe_list_accounts();
DROP FUNCTION IF EXISTS stripe_set_account_status_from_webhook(TEXT, TEXT, TEXT);
DROP FUNCTION IF EXISTS stripe_lookup_account_for_webhook(TEXT);
DROP FUNCTION IF EXISTS stripe_global_institution_counts();

DROP TABLE IF EXISTS stripe_fc_accounts;
DROP TABLE IF EXISTS workspace_stripe_customers;
DROP TABLE IF EXISTS workspace_stripe_quotas;
