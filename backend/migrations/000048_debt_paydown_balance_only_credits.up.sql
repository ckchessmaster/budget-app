-- Balance-only credits on DEBT_PAYDOWN credit cards.
--
-- A positive credit on a DEBT_PAYDOWN card is either a statement credit / points
-- redemption (marked by the user via "Apply as debt reduction") or the card-side leg
-- of a checking->card debt payment (marked automatically by transfer detection).
-- Either way it reduces the synced card balance but must NOT count toward the monthly
-- cash budget category math, the Paid badge, or Savings Rate debt payments, and must
-- stay out of the To Review queue.
--
-- is_transfer is deliberately left untouched: it is a generated column over
-- transfer_linked_transaction_id / is_manual_transfer, and a real debt payment is not
-- an internal transfer, so neither leg gets a transfer link.
ALTER TABLE transactions
    ADD COLUMN IF NOT EXISTS is_debt_credit_excluded BOOLEAN NOT NULL DEFAULT FALSE;