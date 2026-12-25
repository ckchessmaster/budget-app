-- Emergency runway now combines ALL non-SWEEP (ROLLOVER_BALANCE / TARGET_CAP) savings
-- categories with unallocated liquid cash instead of matching category names against
-- '%emergency%'. This opt-out flag lets users exclude specific savings categories
-- (e.g. Taxes, Vacation Fund) from the runway calculation. Default FALSE keeps every
-- existing category included, so no backfill is needed.
ALTER TABLE categories
    ADD COLUMN IF NOT EXISTS exclude_from_runway BOOLEAN NOT NULL DEFAULT FALSE;