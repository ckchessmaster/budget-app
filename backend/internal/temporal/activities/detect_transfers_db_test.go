package activities

import (
	"context"
	"testing"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
)

// TestDetectAndLinkTransfersActivity_DebtPaydownPayment verifies that a bank outflow paired
// with a DEBT_PAYDOWN credit card inflow is recorded as a loan-style debt payment (outflow
// categorized to the card's payoff category, inflow neutralized as a balance-only credit) rather
// than an internal transfer, and that a PAY_IN_FULL card pair still links as a transfer.
func TestDetectAndLinkTransfersActivity_DebtPaydownPayment(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	t.Run("bank -> DEBT_PAYDOWN card payment is a debt payment, not a transfer", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)

		payoffCatID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $2, 'Credit Card Debt', 'Debt', 300.00)
		`, payoffCatID, wsID); err != nil {
			t.Fatalf("seed category: %v", err)
		}

		checkingID := uuid.New()
		cardID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget, card_mode, debt_payoff_category_id)
			VALUES ($1, $3, 'Checking', 'checking', 1000.00, TRUE, 'PAY_IN_FULL', NULL),
			       ($2, $3, 'Mastercard', 'credit_card', -1681.69, TRUE, 'DEBT_PAYDOWN', $4)
		`, checkingID, cardID, wsID, payoffCatID); err != nil {
			t.Fatalf("seed accounts: %v", err)
		}

		outID := uuid.New()
		inID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $3, $4, 'BANK_FEED', 'POSTED', -200.00, 'Payment - AutoPay', CURRENT_DATE, TRUE),
			       ($2, $3, $5, 'BANK_FEED', 'POSTED',  200.00, 'Payment Received',  CURRENT_DATE, TRUE)
		`, outID, inID, wsID, checkingID, cardID); err != nil {
			t.Fatalf("seed payment pair: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		linked, err := acts.DetectAndLinkTransfersActivity(ctx, temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
		if err != nil {
			t.Fatalf("DetectAndLinkTransfersActivity: %v", err)
		}
		if linked != 1 {
			t.Fatalf("expected 1 debt payment recorded, got %d", linked)
		}

		// Bank outflow: categorized to the payoff category and NOT a transfer (loan-payment style).
		var outCat *uuid.UUID
		var outTransfer bool
		if err := adminPool.QueryRow(ctx, `
			SELECT category_id, is_transfer FROM transactions WHERE id = $1
		`, outID).Scan(&outCat, &outTransfer); err != nil {
			t.Fatalf("query outflow: %v", err)
		}
		if outCat == nil || *outCat != payoffCatID {
			t.Fatalf("expected outflow categorized to payoff category %s, got %v", payoffCatID, outCat)
		}
		if outTransfer {
			t.Fatalf("expected outflow is_transfer = FALSE (a debt payment is not an internal transfer)")
		}

		// Card inflow: neutralized balance-only credit, excluded from budget math and review.
		var inCat *uuid.UUID
		var inExcluded, inReviewIgnored, inTransfer bool
		if err := adminPool.QueryRow(ctx, `
			SELECT category_id, is_debt_credit_excluded, review_ignored, is_transfer
			FROM transactions WHERE id = $1
		`, inID).Scan(&inCat, &inExcluded, &inReviewIgnored, &inTransfer); err != nil {
			t.Fatalf("query inflow: %v", err)
		}
		if inCat != nil {
			t.Fatalf("expected inflow category cleared, got %v", inCat)
		}
		if !inExcluded {
			t.Fatalf("expected inflow is_debt_credit_excluded = TRUE")
		}
		if !inReviewIgnored {
			t.Fatalf("expected inflow review_ignored = TRUE")
		}
		if inTransfer {
			t.Fatalf("expected inflow is_transfer = FALSE")
		}

		// Idempotent: a second run must skip the excluded inflow and change nothing.
		linked2, err := acts.DetectAndLinkTransfersActivity(ctx, temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
		if err != nil {
			t.Fatalf("second DetectAndLinkTransfersActivity: %v", err)
		}
		if linked2 != 0 {
			t.Fatalf("expected 0 additional changes on re-run, got %d", linked2)
		}
	})

	t.Run("bank -> PAY_IN_FULL card payment still links as a transfer", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)

		checkingID := uuid.New()
		cardID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget, card_mode)
			VALUES ($1, $3, 'Checking', 'checking', 1000.00, TRUE, 'PAY_IN_FULL'),
			       ($2, $3, 'Visa Signature', 'credit_card', -500.00, TRUE, 'PAY_IN_FULL')
		`, checkingID, cardID, wsID); err != nil {
			t.Fatalf("seed accounts: %v", err)
		}

		outID := uuid.New()
		inID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $3, $4, 'BANK_FEED', 'POSTED', -200.00, 'Payment - AutoPay', CURRENT_DATE, TRUE),
			       ($2, $3, $5, 'BANK_FEED', 'POSTED',  200.00, 'Payment Received',  CURRENT_DATE, TRUE)
		`, outID, inID, wsID, checkingID, cardID); err != nil {
			t.Fatalf("seed payment pair: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		linked, err := acts.DetectAndLinkTransfersActivity(ctx, temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
		if err != nil {
			t.Fatalf("DetectAndLinkTransfersActivity: %v", err)
		}
		if linked != 1 {
			t.Fatalf("expected 1 transfer linked, got %d", linked)
		}

		// Both legs are transfer-linked with cleared categories, and neither is a debt credit.
		var outTransfer, inTransfer bool
		var outExcluded, inExcluded bool
		if err := adminPool.QueryRow(ctx, `
			SELECT o.is_transfer, o.is_debt_credit_excluded, i.is_transfer, i.is_debt_credit_excluded
			FROM transactions o, transactions i
			WHERE o.id = $1 AND i.id = $2
		`, outID, inID).Scan(&outTransfer, &outExcluded, &inTransfer, &inExcluded); err != nil {
			t.Fatalf("query legs: %v", err)
		}
		if !outTransfer || !inTransfer {
			t.Fatalf("expected both legs is_transfer = TRUE for a PAY_IN_FULL payment, got out=%v in=%v", outTransfer, inTransfer)
		}
		if outExcluded || inExcluded {
			t.Fatalf("expected no debt-credit exclusion on a PAY_IN_FULL payment")
		}
	})
}
