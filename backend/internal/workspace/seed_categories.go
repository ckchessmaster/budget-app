package workspace

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type SeedCategory struct {
	Name          string
	GroupName     string
	RolloverMode  string
	MonthlyBudget decimal.Decimal
	TargetAmount  *decimal.Decimal
	TargetCadence string
	SortOrder     int
	IsEssential   bool
}

var defaultCategories = []SeedCategory{
	// Essentials
	{Name: "Rent/Mortgage", GroupName: "Essentials", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 1, TargetCadence: "NONE", IsEssential: true},
	{Name: "Utilities", GroupName: "Essentials", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 2, TargetCadence: "NONE", IsEssential: true},
	{Name: "Groceries", GroupName: "Essentials", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 3, TargetCadence: "NONE", IsEssential: true},
	{Name: "Transportation", GroupName: "Essentials", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 4, TargetCadence: "NONE", IsEssential: true},

	// Lifestyle
	{Name: "Dining Out", GroupName: "Lifestyle", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 5, TargetCadence: "NONE"},
	{Name: "Entertainment", GroupName: "Lifestyle", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 6, TargetCadence: "NONE"},
	{Name: "Personal Care", GroupName: "Lifestyle", RolloverMode: "SWEEP", MonthlyBudget: decimal.Zero, SortOrder: 7, TargetCadence: "NONE"},

	// Sinking Funds
	{Name: "Auto Maintenance", GroupName: "Sinking Funds", RolloverMode: "ROLLOVER_BALANCE", MonthlyBudget: decimal.Zero, SortOrder: 8, TargetCadence: "NONE"},
	{Name: "Medical Buffer", GroupName: "Sinking Funds", RolloverMode: "ROLLOVER_BALANCE", MonthlyBudget: decimal.Zero, SortOrder: 9, TargetCadence: "NONE"},
	{
		Name:          "Emergency Fund",
		GroupName:     "Sinking Funds",
		RolloverMode:  "TARGET_CAP",
		MonthlyBudget: decimal.Zero,
		TargetAmount:  decimalPtr(decimal.NewFromInt(1000)),
		SortOrder:     10,
		TargetCadence: "NONE",
	},
}

func decimalPtr(d decimal.Decimal) *decimal.Decimal {
	return &d
}

// SeedDefaultCategories inserts the default 10 categories for a newly created workspace
// and initializes the current UTC month's budget snapshot so past uninitialized months start empty.
func SeedDefaultCategories(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error {
	now := time.Now().UTC()
	ym := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	if _, err := tx.Exec(ctx, `
		INSERT INTO monthly_budget_metadata (workspace_id, year_month)
		VALUES ($1, $2::date)
		ON CONFLICT (workspace_id, year_month) DO NOTHING
	`, workspaceID, ym); err != nil {
		return fmt.Errorf("failed to initialize month metadata: %w", err)
	}

	for _, cat := range defaultCategories {
		var targetAmount *string
		if cat.TargetAmount != nil {
			s := cat.TargetAmount.StringFixed(2)
			targetAmount = &s
		}

		var catID uuid.UUID
		err := tx.QueryRow(ctx, `
			INSERT INTO categories (
				id, workspace_id, name, group_name, monthly_budget,
				rollover_mode, target_amount, target_cadence, sort_order, is_essential
			) VALUES (
				gen_random_uuid(), $1, $2, $3, $4,
				$5, $6, $7, $8, $9
			)
			RETURNING id
		`, workspaceID, cat.Name, cat.GroupName, cat.MonthlyBudget,
			cat.RolloverMode, targetAmount, cat.TargetCadence, cat.SortOrder, cat.IsEssential).Scan(&catID)
		if err != nil {
			return fmt.Errorf("failed to seed category %s: %w", cat.Name, err)
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_category_budgets (
				workspace_id, category_id, year_month, original_planned, carryover_balance,
				name, group_name, rollover_mode, target_amount, target_cadence, sort_order
			) VALUES (
				$1, $2, $3::date, $4, 0.00,
				$5, $6, $7, $8, $9, $10
			)
			ON CONFLICT (workspace_id, category_id, year_month) DO NOTHING
		`, workspaceID, catID, ym, cat.MonthlyBudget,
			cat.Name, cat.GroupName, cat.RolloverMode, targetAmount, cat.TargetCadence, cat.SortOrder); err != nil {
			return fmt.Errorf("failed to seed monthly snapshot for %s: %w", cat.Name, err)
		}
	}
	return nil
}
