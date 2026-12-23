DROP INDEX IF EXISTS idx_tx_receipt_links_unique_tx;
DROP POLICY IF EXISTS receipt_rejected_matches_isolation ON receipt_rejected_matches;
DROP TABLE IF EXISTS receipt_rejected_matches;
