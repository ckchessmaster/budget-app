package transaction

import (
	"context"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestManualLinkAndUnlinkTransfer_DB(t *testing.T) {
	adminPool, appPool, wsID, userID := openTestDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	acctRepo := account.NewRepo()
	txRepo := NewRepo()
	svc := NewService(txRepo, acctRepo)

	checkingID := uuid.New()
	venmoID := uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $3, 'Chase Checking', 'checking', 1000.00, TRUE),
		       ($2, $3, 'Venmo - Personal', 'checking', 50.00, TRUE)
	`, checkingID, venmoID, wsID)
	if err != nil {
		t.Fatal(err)
	}

	ctx = db.WithWorkspaceID(ctx, wsID)
	now := time.Now().UTC()

	// 1. Two-tx manual link & unlink
	var txA, txB *Transaction
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var e error
		txA, e = svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
			AccountID:       checkingID,
			TotalAmount:     decimal.RequireFromString("-100.00"),
			MerchantRaw:     "VENMO CASHOUT",
			Origin:          OriginBankFeed,
			Status:          StatusPosted,
			TransactionDate: now,
		})
		if e != nil {
			return e
		}
		txB, e = svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
			AccountID:       venmoID,
			TotalAmount:     decimal.RequireFromString("100.00"),
			MerchantRaw:     "Bank Reload",
			Origin:          OriginBankFeed,
			Status:          StatusPosted,
			TransactionDate: now.AddDate(0, 0, 2),
		})
		if e != nil {
			return e
		}

		cands, e := svc.ListTransferCandidates(ctx, tx, txA.ID)
		if e != nil {
			return e
		}
		if len(cands) != 1 || cands[0].ID != txB.ID {
			t.Fatalf("expected txB candidate, got %+v", cands)
		}

		linked, e := svc.LinkTransfer(ctx, tx, txA.ID, &txB.ID, nil)
		if e != nil {
			return e
		}
		if !linked.IsTransfer || linked.TransferLinkedTransactionID == nil || *linked.TransferLinkedTransactionID != txB.ID {
			t.Fatalf("expected bidirectional transfer link, got %+v", linked)
		}

		unlinked, e := svc.UnlinkTransfer(ctx, tx, txA.ID)
		if e != nil {
			return e
		}
		if unlinked.IsTransfer || unlinked.TransferLinkedTransactionID != nil {
			t.Fatalf("expected unlinked transaction, got %+v", unlinked)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("two-tx link/unlink failed: %v", err)
	}

	// 2. Split-funded / pass-through single-leg link to target account creates synthetic leg, and unlink deletes synthetic leg.
	var splitChkTx *Transaction
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var e error
		splitChkTx, e = svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
			AccountID:       checkingID,
			TotalAmount:     decimal.RequireFromString("-15.00"),
			MerchantRaw:     "VENMO PAYMENT",
			Origin:          OriginBankFeed,
			Status:          StatusPosted,
			TransactionDate: now,
		})
		if e != nil {
			return e
		}
		linked, e := svc.LinkTransfer(ctx, tx, splitChkTx.ID, nil, &venmoID)
		if e != nil {
			return e
		}
		if !linked.IsTransfer || linked.TransferLinkedTransactionID == nil {
			t.Fatalf("expected synthetic transfer link, got %+v", linked)
		}
		syn, e := txRepo.GetByID(ctx, tx, *linked.TransferLinkedTransactionID)
		if e != nil {
			return e
		}
		if !syn.IsSyntheticTransfer || !syn.Amount.Equal(decimal.RequireFromString("15.00")) || syn.AccountID != venmoID {
			t.Fatalf("unexpected synthetic row: %+v", syn)
		}

		unlinked, e := svc.UnlinkTransfer(ctx, tx, splitChkTx.ID)
		if e != nil {
			return e
		}
		if unlinked.IsTransfer {
			t.Fatalf("expected unlinked checking tx")
		}
		if _, gErr := txRepo.GetByID(ctx, tx, syn.ID); gErr != ErrTransactionNotFound {
			t.Fatalf("expected synthetic row to be deleted on unlink, got err=%v", gErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("synthetic link/unlink failed: %v", err)
	}
}
