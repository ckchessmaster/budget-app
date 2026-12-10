-- Feed cutover date: set when a budget account is (re)linked to a bank feed provider
-- while it already carries BANK_FEED history from another provider or an earlier link.
-- Incoming POSTED transactions strictly before this date are skipped by both sync
-- activities; rows inside the overlap window are matched and adopted in place so a
-- SimpleFIN <-> Plaid migration does not duplicate transactions.

ALTER TABLE accounts ADD COLUMN IF NOT EXISTS feed_cutover_date DATE;
