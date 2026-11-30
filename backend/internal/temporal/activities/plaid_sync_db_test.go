package activities

import (
	"context"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/plaid"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type fakePlaidSyncClient struct {
	plaid.Client
	pages []*plaid.TransactionsSyncResponse
	err   error
	calls int
}

func (f *fakePlaidSyncClient) TransactionsSync(_ context.Context, _ string, _ string) (*plaid.TransactionsSyncResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.calls >= len(f.pages) {
		return &plaid.TransactionsSyncResponse{NextCursor: "cursor-done"}, nil
	}
	p := f.pages[f.calls]
	f.calls++
	return p, nil
}

func TestPlaidSyncAndVenmoTransferMatcher_DB_RLS(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	defer adminPool.Close()
	defer appPool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	userID := uuid.New()
	prov := workspace.NewProvisioner()
	res, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatalf("EnsureWorkspaceProvisioned: %v", err)
	}
	wsID := res.WorkspaceID
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	}()

	// Seed Checking and Venmo budget accounts + workspace_plaid_quotas + plaid_items + plaid_accounts.
	checkingID := uuid.New()
	venmoID := uuid.New()
	itemUUID := uuid.New()
	plaidItemStr := "plaid-item-" + itemUUID.String()[:8]
	plaidAcctID := "plaid-acct-" + venmoID.String()[:8]

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	vault, err := crypto.NewAESGCMVault(key)
	if err != nil {
		t.Fatal(err)
	}
	encToken, err := vault.Encrypt("access-sandbox-secret")
	if err != nil {
		t.Fatal(err)
	}

	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspace_plaid_quotas (workspace_id, plaid_enabled, max_allowed_items)
		VALUES ($1, TRUE, 2)
	`, wsID)
	if err != nil {
		t.Fatalf("seed quota: %v", err)
	}

	_, err = adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $3, 'Chase Checking', 'checking', 1000.00, TRUE),
		       ($2, $3, 'Venmo - Personal', 'checking', 50.00, TRUE)
	`, checkingID, venmoID, wsID)
	if err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	_, err = adminPool.Exec(ctx, `
		INSERT INTO plaid_items (id, workspace_id, connected_by_user_id, plaid_item_id, access_token_encrypted, institution_id, institution_name, status)
		VALUES ($1, $2, $3, $4, $5, 'ins_venmo', 'Venmo', 'active')
	`, itemUUID, wsID, userID, plaidItemStr, encToken)
	if err != nil {
		t.Fatalf("seed plaid_items: %v", err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM plaid_items WHERE id = $1", itemUUID)
	}()

	_, err = adminPool.Exec(ctx, `
		INSERT INTO plaid_accounts (workspace_id, plaid_item_id, budget_account_id, plaid_account_id, name, account_type, account_subtype, current_balance)
		VALUES ($1, $2, $3, $4, 'Venmo Balance', 'depository', 'checking', 50.00)
	`, wsID, itemUUID, venmoID, plaidAcctID)
	if err != nil {
		t.Fatalf("seed plaid_accounts: %v", err)
	}

	// Insert a Checking VENMO PAYMENT -$25.00 from SimpleFIN/bank feed.
	chkTxID := uuid.New()
	txDate := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	_, err = adminPool.Exec(ctx, `
		INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
		VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', -25.00, 'VENMO PAYMENT', $4, TRUE)
	`, chkTxID, wsID, checkingID, txDate)
	if err != nil {
		t.Fatalf("seed checking tx: %v", err)
	}

	// Plaid returns Venmo P2P debit ($25.00 positive in Plaid -> -$25.00 in ledger) with NO +$25 funding leg.
	curBal := 50.00
	client := &fakePlaidSyncClient{
		pages: []*plaid.TransactionsSyncResponse{
			{
				Accounts: []plaid.PlaidAccountDTO{
					{
						AccountID: plaidAcctID,
						Name:      "Venmo Balance",
						Type:      "depository",
						Subtype:   "checking",
						Balances:  plaid.PlaidBalances{Current: &curBal},
					},
				},
				Added: []plaid.PlaidTransactionDTO{
					{
						TransactionID: "v-tx-1",
						AccountID:     plaidAcctID,
						Amount:        25.00, // Plaid positive = outflow
						Date:          txDate,
						Name:          "@friend Dinner",
						Pending:       false,
					},
				},
				NextCursor: "cursor-1",
				HasMore:    false,
			},
		},
	}

	plaidActs := &PlaidActivities{Pool: appPool, Client: client, Vault: vault}
	bankActs := &BankActivities{Pool: appPool, Vault: vault}
	scope := temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}

	listed, err := plaidActs.ListActivePlaidItemsActivity(ctx, scope)
	if err != nil || len(listed) != 1 || listed[0] != itemUUID {
		t.Fatalf("ListActivePlaidItemsActivity = %v, err=%v", listed, err)
	}

	syncRes, err := plaidActs.SyncPlaidItemActivity(ctx, SyncPlaidItemInput{
		SyncScope:   scope,
		PlaidItemID: itemUUID,
	})
	if err != nil {
		t.Fatalf("SyncPlaidItemActivity: %v", err)
	}
	if syncRes.AddedCount != 1 {
		t.Fatalf("AddedCount = %d, want 1", syncRes.AddedCount)
	}

	linked, err := bankActs.DetectAndLinkTransfersActivity(ctx, scope)
	if err != nil {
		t.Fatalf("DetectAndLinkTransfersActivity: %v", err)
	}
	if linked != 1 {
		t.Fatalf("TransfersLinked = %d, want 1", linked)
	}

	// Verify checking tx is linked to synthetic +$25 Venmo transfer, and Venmo P2P -$25 remains unlinked expense!
	var chkTransferID *uuid.UUID
	if err := adminPool.QueryRow(ctx, `SELECT transfer_linked_transaction_id FROM transactions WHERE id = $1`, chkTxID).Scan(&chkTransferID); err != nil {
		t.Fatal(err)
	}
	if chkTransferID == nil {
		t.Fatal("expected checking VENMO PAYMENT to be linked to synthetic Venmo transfer")
	}

	var synAmt decimal.Decimal
	var synFlag bool
	if err := adminPool.QueryRow(ctx, `SELECT amount, is_synthetic_transfer FROM transactions WHERE id = $1`, *chkTransferID).Scan(&synAmt, &synFlag); err != nil {
		t.Fatal(err)
	}
	if !synFlag || !synAmt.Equal(decimal.RequireFromString("25.00")) {
		t.Fatalf("unexpected synthetic row: amt=%s syn=%v", synAmt, synFlag)
	}

	var p2pLinked *uuid.UUID
	var p2pAmt decimal.Decimal
	if err := adminPool.QueryRow(ctx, `
		SELECT amount, transfer_linked_transaction_id
		FROM transactions
		WHERE workspace_id = $1 AND external_transaction_id = 'plaid:v-tx-1'
	`, wsID).Scan(&p2pAmt, &p2pLinked); err != nil {
		t.Fatal(err)
	}
	if !p2pAmt.Equal(decimal.RequireFromString("-25.00")) || p2pLinked != nil {
		t.Fatalf("expected Venmo P2P -$25.00 to stay unlinked for categorization, got amt=%s linked=%v", p2pAmt, p2pLinked)
	}

	// Verify ITEM_LOGIN_REQUIRED marks item status = 'login_required'
	client.err = &plaid.APIError{StatusCode: 400, ErrorType: "ITEM_ERROR", ErrorCode: "ITEM_LOGIN_REQUIRED", ErrorMessage: "reauth"}
	_, err = plaidActs.SyncPlaidItemActivity(ctx, SyncPlaidItemInput{SyncScope: scope, PlaidItemID: itemUUID})
	if err == nil {
		t.Fatal("expected error on ITEM_LOGIN_REQUIRED")
	}
	var itemStatus string
	if err := adminPool.QueryRow(ctx, `SELECT status FROM plaid_items WHERE id = $1`, itemUUID).Scan(&itemStatus); err != nil {
		t.Fatal(err)
	}
	if itemStatus != "login_required" {
		t.Fatalf("itemStatus = %q, want login_required", itemStatus)
	}
}

func TestPlaidSync_SkipsWhenNoMappedAccountsAndPreservesCursor(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	defer adminPool.Close()
	defer appPool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	userID := uuid.New()
	res, err := workspace.NewProvisioner().EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatalf("EnsureWorkspaceProvisioned: %v", err)
	}
	wsID := res.WorkspaceID
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	}()

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 2)
	}
	vault, err := crypto.NewAESGCMVault(key)
	if err != nil {
		t.Fatal(err)
	}
	encToken, err := vault.Encrypt("access-sandbox-unmapped")
	if err != nil {
		t.Fatal(err)
	}

	itemUUID := uuid.New()
	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspace_plaid_quotas (workspace_id, plaid_enabled, max_allowed_items)
		VALUES ($1, TRUE, 2)
	`, wsID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = adminPool.Exec(ctx, `
		INSERT INTO plaid_items (id, workspace_id, connected_by_user_id, plaid_item_id, access_token_encrypted, institution_id, institution_name, status)
		VALUES ($1, $2, $3, $4, $5, 'ins_venmo', 'Venmo', 'active')
	`, itemUUID, wsID, userID, "plaid-item-unmapped-"+itemUUID.String()[:8], encToken)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM plaid_items WHERE id = $1", itemUUID)
	}()

	// Unmapped plaid_account (budget_account_id IS NULL).
	_, err = adminPool.Exec(ctx, `
		INSERT INTO plaid_accounts (workspace_id, plaid_item_id, budget_account_id, plaid_account_id, name, account_type, account_subtype, current_balance)
		VALUES ($1, $2, NULL, 'plaid-acct-unmapped', 'Personal Profile', 'depository', 'checking', 0.00)
	`, wsID, itemUUID)
	if err != nil {
		t.Fatal(err)
	}

	client := &fakePlaidSyncClient{
		pages: []*plaid.TransactionsSyncResponse{
			{
				Added: []plaid.PlaidTransactionDTO{
					{
						TransactionID: "should-not-drop",
						AccountID:     "plaid-acct-unmapped",
						Amount:        20.00,
						Date:          "2026-11-15",
						Name:          "Venmo Tip",
					},
				},
				NextCursor: "cursor-would-skip-tx",
			},
		},
	}

	plaidActs := &PlaidActivities{Pool: appPool, Client: client, Vault: vault}
	syncRes, err := plaidActs.SyncPlaidItemActivity(ctx, SyncPlaidItemInput{
		SyncScope:   temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		PlaidItemID: itemUUID,
	})
	if err != nil {
		t.Fatalf("SyncPlaidItemActivity error: %v", err)
	}
	if syncRes.FetchedCount != 0 || client.calls != 0 {
		t.Fatalf("expected TransactionsSync not to be called when no accounts are mapped; calls=%d fetched=%d", client.calls, syncRes.FetchedCount)
	}

	var cursor *string
	if err := adminPool.QueryRow(ctx, `SELECT sync_cursor FROM plaid_items WHERE id = $1`, itemUUID).Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	if cursor != nil {
		t.Fatalf("expected sync_cursor to remain NULL while unmapped, got %q", *cursor)
	}
}
