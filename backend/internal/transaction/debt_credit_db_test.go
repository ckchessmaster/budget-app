package transaction

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// TestUpdateTransaction_DebtCreditExclusion verifies the "Apply as debt reduction" backend:
// marking a positive credit on a DEBT_PAYDOWN card as a balance-only credit succeeds and clears
// its categorization, invalid targets are rejected, and undo restores the row.
func TestUpdateTransaction_DebtCreditExclusion(t *testing.T) {
	_, appPool, wsID, userID := openTestDB(t)
	acctRepo := account.NewRepo()
	svc := NewService(NewRepo(), acctRepo)
	ctx := context.Background()

	yes := true
	no := false

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		// Debt-payoff category for the DEBT_PAYDOWN card.
		payoffCatID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $2, 'Credit Card Debt', 'Debt', 300.00)
		`, payoffCatID, wsID); err != nil {
			return err
		}

		debtCard := &account.Account{
			WorkspaceID:          wsID,
			Name:                 "Mastercard",
			Type:                 account.CreditCard,
			CurrentBalance:       decimal.NewFromFloat(-1681.69),
			CardMode:             account.DebtPaydown,
			DebtPayoffCategoryID: &payoffCatID,
		}
		if err := acctRepo.Create(ctx, tx, debtCard); err != nil {
			return err
		}

		payInFullCard := &account.Account{
			WorkspaceID:    wsID,
			Name:           "Visa Signature",
			Type:           account.CreditCard,
			CurrentBalance: decimal.NewFromFloat(-500.00),
			CardMode:       account.PayInFull,
		}
		if err := acctRepo.Create(ctx, tx, payInFullCard); err != nil {
			return err
		}

		now := time.Now().UTC()

		// A positive statement credit on the DEBT_PAYDOWN card, initially categorized.
		credit, err := svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
			AccountID:       debtCard.ID,
			TotalAmount:     decimal.NewFromFloat(58.13),
			MerchantRaw:     "POINTS REDEMPTION",
			CategoryID:      &payoffCatID,
			TransactionDate: now,
		})
		if err != nil {
			return err
		}

		// Marking it as a balance-only debt reduction succeeds.
		marked, err := svc.UpdateTransaction(ctx, tx, credit.ID, UpdateTransactionRequest{
			IsDebtCreditExcluded: &yes,
		})
		if err != nil {
			return err
		}
		if !marked.IsDebtCreditExcluded {
			t.Errorf("expected IsDebtCreditExcluded = true after marking")
		}
		if marked.CategoryID != nil {
			t.Errorf("expected category cleared, got %v", marked.CategoryID)
		}
		if !marked.ReviewIgnored {
			t.Errorf("expected review_ignored = true after marking")
		}
		if marked.NeedsReview {
			t.Errorf("expected needs_review = false after marking")
		}

		// Undo restores the row for categorization.
		unmarked, err := svc.UpdateTransaction(ctx, tx, credit.ID, UpdateTransactionRequest{
			IsDebtCreditExcluded: &no,
		})
		if err != nil {
			return err
		}
		if unmarked.IsDebtCreditExcluded {
			t.Errorf("expected IsDebtCreditExcluded = false after undo")
		}
		if unmarked.ReviewIgnored {
			t.Errorf("expected review_ignored = false after undo")
		}

		// Re-mark, then assign a real category: categorizing lifts the exclusion so the
		// credit participates in budget math again instead of carrying a category while
		// staying excluded from spend.
		if _, err := svc.UpdateTransaction(ctx, tx, credit.ID, UpdateTransactionRequest{
			IsDebtCreditExcluded: &yes,
		}); err != nil {
			return err
		}
		recategorized, err := svc.UpdateTransaction(ctx, tx, credit.ID, UpdateTransactionRequest{
			CategoryID: &payoffCatID,
		})
		if err != nil {
			return err
		}
		if recategorized.IsDebtCreditExcluded {
			t.Errorf("expected exclusion lifted after assigning a category")
		}
		if recategorized.CategoryID == nil || *recategorized.CategoryID != payoffCatID {
			t.Errorf("expected category %s assigned, got %v", payoffCatID, recategorized.CategoryID)
		}

		// A debit (negative) on the same card cannot be marked as a debt reduction.
		debit, err := svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
			AccountID:       debtCard.ID,
			TotalAmount:     decimal.NewFromFloat(-50.00),
			MerchantRaw:     "STORE PURCHASE",
			TransactionDate: now,
		})
		if err != nil {
			return err
		}
		if _, err := svc.UpdateTransaction(ctx, tx, debit.ID, UpdateTransactionRequest{
			IsDebtCreditExcluded: &yes,
		}); !errors.Is(err, ErrInvalidDebtCreditExclusion) {
			t.Errorf("expected ErrInvalidDebtCreditExclusion for a debit, got %v", err)
		}

		// A positive credit on a PAY_IN_FULL card cannot be marked either.
		pifCredit, err := svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
			AccountID:       payInFullCard.ID,
			TotalAmount:     decimal.NewFromFloat(25.00),
			MerchantRaw:     "REFUND",
			TransactionDate: now,
		})
		if err != nil {
			return err
		}
		if _, err := svc.UpdateTransaction(ctx, tx, pifCredit.ID, UpdateTransactionRequest{
			IsDebtCreditExcluded: &yes,
		}); !errors.Is(err, ErrInvalidDebtCreditExclusion) {
			t.Errorf("expected ErrInvalidDebtCreditExclusion for a PAY_IN_FULL card credit, got %v", err)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("debt credit exclusion test: %v", err)
	}
}
