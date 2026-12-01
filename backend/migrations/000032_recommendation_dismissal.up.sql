ALTER TABLE monthly_category_budgets
    ADD COLUMN IF NOT EXISTS recommendation_dismissed_at TIMESTAMPTZ;
