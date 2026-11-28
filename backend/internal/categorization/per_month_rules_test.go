package categorization

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openCategorizationTestDB(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	adminURL := os.Getenv("DATABASE_URL")
	if adminURL == "" {
		adminURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}
	appURL := os.Getenv("TEST_DATABASE_URL")
	if appURL == "" {
		appURL = adminURL
	}

	adminPool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Skipf("skipping DB test (admin pool error): %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping DB test (postgres unreachable): %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping DB test (app pool error): %v", err)
	}

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Rules Test WS')", wsID); err != nil {
		adminPool.Close()
		appPool.Close()
		t.Fatalf("create test workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		adminPool.Close()
		appPool.Close()
		t.Fatalf("create test member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool, wsID, userID
}

func TestApplyRulesSkipsOrphanedCategoryInTargetMonth(t *testing.T) {
	_, appPool, wsID, userID := openCategorizationTestDB(t)
	ctx := context.Background()

	now := time.Now().UTC()
	curYM := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	prevYM := curYM.AddDate(0, -1, 0)

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		acctID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Checking', 'checking', 1000.00, TRUE)
		`, acctID, wsID); err != nil {
			return err
		}

		// Initialize prevYM and curYM: oldCat exists ONLY in prevYM, not curYM.
		oldCatID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $2, 'Old Gym', 'Lifestyle', 50.00)
		`, oldCatID, wsID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_budget_metadata (workspace_id, year_month)
			VALUES ($1, $2::date), ($1, $3::date)
		`, wsID, prevYM, curYM); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_category_budgets (workspace_id, category_id, year_month, original_planned, name, group_name, rollover_mode, target_cadence, sort_order)
			VALUES ($1, $2, $3::date, 50.00, 'Old Gym', 'Lifestyle', 'SWEEP', 'NONE', 0)
		`, wsID, oldCatID, prevYM); err != nil {
			return err
		}

		if _, err := CreateRule(ctx, tx, CreateRuleRequest{
			MatchType:       MatchTypeContains,
			MerchantPattern: "EQUINOX",
			Direction:       DirectionExpense,
			CategoryID:      &oldCatID,
		}); err != nil {
			return err
		}

		// Insert an uncategorized transaction in curYM matching EQUINOX.
		curTxID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', -50.00, 'EQUINOX CLUB', $4::date, TRUE)
		`, curTxID, wsID, acctID, curYM.AddDate(0, 0, 3).Format("2006-01-02")); err != nil {
			return err
		}

		applied, err := ApplyRulesToWorkspace(ctx, tx, wsID)
		if err != nil {
			return err
		}
		if applied != 0 {
			t.Fatalf("expected orphaned rule to apply 0 times in curYM, got %d", applied)
		}

		orphanedCount, err := CountOrphanedRules(ctx, tx)
		if err != nil {
			return err
		}
		if orphanedCount != 1 {
			t.Fatalf("CountOrphanedRules = %d, want 1", orphanedCount)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("TestApplyRulesSkipsOrphanedCategoryInTargetMonth failed: %v", err)
	}
}
