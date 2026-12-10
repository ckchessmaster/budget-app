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
	"github.com/jackc/pgx/v5/pgxpool"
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

// plaidTestEnv bundles the rows a Plaid sync test seeds and the pools it drives.
type plaidTestEnv struct {
	adminPool *pgxpool.Pool
	appPool   *pgxpool.Pool
	wsID      uuid.UUID
	userID    uuid.UUID
	acctID    uuid.UUID
	itemUUID  uuid.UUID
	plaidAcct string
	vault     crypto.Vault
}

// setupPlaidTestEnv provisions a workspace with one enabled Plaid item linked to a single
// checking account, ready for SyncPlaidItemActivity. plaid_items is the one table that does not
// cascade on workspace delete, so it is cleaned up explicitly.
func setupPlaidTestEnv(t *testing.T) plaidTestEnv {
	t.Helper()
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	vault, err := crypto.NewAESGCMVault(key)
	if err != nil {
		t.Fatal(err)
	}
	encToken, err := vault.Encrypt("access-sandbox-test")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_plaid_quotas (workspace_id, plaid_enabled, max_allowed_items)
		VALUES ($1, TRUE, 5)
	`, wsID); err != nil {
		t.Fatalf("seed quota: %v", err)
	}

	acctID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'Plaid Checking', 'checking', 1000.00, TRUE)
	`, acctID, wsID); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	itemUUID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO plaid_items (id, workspace_id, connected_by_user_id, plaid_item_id, access_token_encrypted, institution_id, institution_name, status)
		VALUES ($1, $2, $3, $4, $5, 'ins_test', 'Test Bank', 'active')
	`, itemUUID, wsID, userID, "plaid-item-"+itemUUID.String()[:8], encToken); err != nil {
		t.Fatalf("seed plaid_items: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM plaid_items WHERE id = $1", itemUUID)
	})

	plaidAcct := "plaid-acct-" + acctID.String()[:8]
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO plaid_accounts (workspace_id, plaid_item_id, budget_account_id, plaid_account_id, name, account_type, account_subtype, current_balance)
		VALUES ($1, $2, $3, $4, 'Plaid Checking', 'depository', 'checking', 1000.00)
	`, wsID, itemUUID, acctID, plaidAcct); err != nil {
		t.Fatalf("seed plaid_accounts: %v", err)
	}

	return plaidTestEnv{
		adminPool: adminPool,
		appPool:   appPool,
		wsID:      wsID,
		userID:    userID,
		acctID:    acctID,
		itemUUID:  itemUUID,
		plaidAcct: plaidAcct,
		vault:     vault,
	}
}

func (e plaidTestEnv) seedPending(t *testing.T, externalTxID, merchant string, amount float64, date string, opts ...func(*pendingSeedOpts)) uuid.UUID {
	t.Helper()
	o := &pendingSeedOpts{}
	for _, apply := range opts {
		apply(o)
	}
	// categorized_by is NOT NULL CHECK IN ('MANUAL','RULE'); an unclassified seed row still
	// needs a valid value (category_id stays NULL, so it does not count as a manual edit).
	categorizedBy := o.categorizedBy
	if categorizedBy == "" {
		categorizedBy = "MANUAL"
	}
	txID := uuid.New()
	if _, err := e.adminPool.Exec(context.Background(), `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, transaction_date, is_cleared, pending_dropped
		) VALUES ($1, $2, $3, $4, 'BANK_FEED', 'PENDING', $5, $6, $7, $8, $9, $10, FALSE, $11)
	`, txID, e.wsID, e.acctID, externalTxID, -amount, merchant, o.merchantClean, o.categoryID, categorizedBy, date, o.pendingDropped); err != nil {
		t.Fatalf("seed pending: %v", err)
	}
	return txID
}

type pendingSeedOpts struct {
	merchantClean  *string
	categoryID     *uuid.UUID
	categorizedBy  string
	pendingDropped bool
}

func withCleanName(s string) func(*pendingSeedOpts) {
	return func(o *pendingSeedOpts) { o.merchantClean = &s }
}
func withManualCategory(catID uuid.UUID) func(*pendingSeedOpts) {
	return func(o *pendingSeedOpts) {
		o.categoryID = &catID
		o.categorizedBy = "MANUAL"
	}
}
func withDropped() func(*pendingSeedOpts) {
	return func(o *pendingSeedOpts) { o.pendingDropped = true }
}

func (e plaidTestEnv) runSync(t *testing.T, resp *plaid.TransactionsSyncResponse) PlaidSyncResult {
	t.Helper()
	client := &fakePlaidSyncClient{pages: []*plaid.TransactionsSyncResponse{resp}}
	acts := &PlaidActivities{Pool: e.appPool, Client: client, Vault: e.vault}
	res, err := acts.SyncPlaidItemActivity(context.Background(), SyncPlaidItemInput{
		SyncScope:   temporalinternal.SyncScope{WorkspaceID: e.wsID, UserID: e.userID},
		PlaidItemID: e.itemUUID,
	})
	if err != nil {
		t.Fatalf("SyncPlaidItemActivity: %v", err)
	}
	return res
}

func plaidBalances() plaid.PlaidBalances {
	bal := 1000.00
	return plaid.PlaidBalances{Current: &bal}
}

// TestPlaidSync_FuzzyPendingToPostedSettle verifies a posted Plaid transaction with no
// pending_transaction_id link still settles a matching pending row in place.
func TestPlaidSync_FuzzyPendingToPostedSettle(t *testing.T) {
	env := setupPlaidTestEnv(t)
	pendingID := env.seedPending(t, "plaid:pend-1", "Burger Bar", 40.00, "2026-11-25", withCleanName("Burger Bar"))

	res := env.runSync(t, &plaid.TransactionsSyncResponse{
		Accounts: []plaid.PlaidAccountDTO{{AccountID: env.plaidAcct, Name: "Plaid Checking", Type: "depository", Subtype: "checking", Balances: plaidBalances()}},
		Added: []plaid.PlaidTransactionDTO{
			{TransactionID: "posted-1", AccountID: env.plaidAcct, Amount: 40.00, Date: "2026-11-27", Name: "Burger Bar", Pending: false},
		},
		NextCursor: "c1",
		HasMore:    false,
	})

	if res.SettledCount != 1 {
		t.Fatalf("SettledCount = %d, want 1 (fuzzy settle)", res.SettledCount)
	}
	if res.AddedCount != 0 {
		t.Fatalf("AddedCount = %d, want 0 (must settle, not insert)", res.AddedCount)
	}

	var status, extID string
	if err := env.adminPool.QueryRow(context.Background(), `
		SELECT status, external_transaction_id FROM transactions WHERE id = $1
	`, pendingID).Scan(&status, &extID); err != nil {
		t.Fatalf("query: %v", err)
	}
	if status != "POSTED" {
		t.Fatalf("status = %q, want POSTED", status)
	}
	if extID != "plaid:posted-1" {
		t.Fatalf("external_transaction_id = %q, want plaid:posted-1", extID)
	}
}

// TestPlaidSync_RemovedPendingMergesIntoPosted verifies a removed pending row that matches an
// existing posted row is merged rather than deleted outright.
func TestPlaidSync_RemovedPendingMergesIntoPosted(t *testing.T) {
	env := setupPlaidTestEnv(t)
	pendingID := env.seedPending(t, "plaid:rp", "Burger Bar", 40.00, "2026-11-25", withCleanName("Burger Bar"))
	_, err := env.adminPool.Exec(context.Background(), `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared
		) VALUES ($1, $2, $3, 'plaid:rp-posted', 'BANK_FEED', 'POSTED', -40.00, 'Burger Bar', 'Burger Bar', '2026-11-27', TRUE)
	`, uuid.New(), env.wsID, env.acctID)
	if err != nil {
		t.Fatalf("seed posted: %v", err)
	}

	res := env.runSync(t, &plaid.TransactionsSyncResponse{
		Accounts:   []plaid.PlaidAccountDTO{{AccountID: env.plaidAcct, Name: "Plaid Checking", Type: "depository", Subtype: "checking", Balances: plaidBalances()}},
		Removed:    []plaid.RemovedTransactionDTO{{TransactionID: "rp", AccountID: env.plaidAcct}},
		NextCursor: "c1",
		HasMore:    false,
	})

	if res.RetroactiveMergedCount != 1 {
		t.Fatalf("RetroactiveMergedCount = %d, want 1", res.RetroactiveMergedCount)
	}
	if res.RemovedCount != 1 {
		t.Fatalf("RemovedCount = %d, want 1", res.RemovedCount)
	}
	var gone bool
	if err := env.adminPool.QueryRow(context.Background(), `
		SELECT NOT EXISTS(SELECT 1 FROM transactions WHERE id = $1)
	`, pendingID).Scan(&gone); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !gone {
		t.Fatal("expected removed pending row to be merged away")
	}
}

// TestPlaidSync_RemovedEditedPendingFlagsDroppedWithAlert verifies a removed pending row carrying
// manual edits is kept, flagged pending_dropped, and surfaced via a DROPPED alert.
func TestPlaidSync_RemovedEditedPendingFlagsDroppedWithAlert(t *testing.T) {
	env := setupPlaidTestEnv(t)
	catID := uuid.New()
	if _, err := env.adminPool.Exec(context.Background(), `
		INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
		VALUES ($1, $2, 'Office', 'Business', 100.00)
	`, catID, env.wsID); err != nil {
		t.Fatalf("seed category: %v", err)
	}
	pendingID := env.seedPending(t, "plaid:re", "Office Supply", 30.00, "2026-11-25",
		withCleanName("Office Supply"), withManualCategory(catID))

	res := env.runSync(t, &plaid.TransactionsSyncResponse{
		Accounts:   []plaid.PlaidAccountDTO{{AccountID: env.plaidAcct, Name: "Plaid Checking", Type: "depository", Subtype: "checking", Balances: plaidBalances()}},
		Removed:    []plaid.RemovedTransactionDTO{{TransactionID: "re", AccountID: env.plaidAcct}},
		NextCursor: "c1",
		HasMore:    false,
	})

	if res.PendingDroppedCount != 1 {
		t.Fatalf("PendingDroppedCount = %d, want 1", res.PendingDroppedCount)
	}
	var dropped bool
	if err := env.adminPool.QueryRow(context.Background(), `
		SELECT pending_dropped FROM transactions WHERE id = $1
	`, pendingID).Scan(&dropped); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !dropped {
		t.Fatal("expected edited removed pending row to be flagged pending_dropped, not deleted")
	}
	var alertTxID *uuid.UUID
	if err := env.adminPool.QueryRow(context.Background(), `
		SELECT transaction_id FROM pending_unmerged_alerts WHERE workspace_id = $1 AND kind = 'DROPPED'
	`, env.wsID).Scan(&alertTxID); err != nil {
		t.Fatalf("query dropped alert: %v", err)
	}
	if alertTxID == nil || *alertTxID != pendingID {
		t.Fatalf("DROPPED alert transaction_id = %v, want %v", alertTxID, pendingID)
	}
}

// TestPlaidSync_RemovedUneditedPendingPrunesWithAlert verifies a removed unedited pending row in
// an open month is deleted and a PRUNED alert records the removal.
func TestPlaidSync_RemovedUneditedPendingPrunesWithAlert(t *testing.T) {
	env := setupPlaidTestEnv(t)
	pendingID := env.seedPending(t, "plaid:ru", "Corner Cafe", 12.50, "2026-11-25")

	res := env.runSync(t, &plaid.TransactionsSyncResponse{
		Accounts:   []plaid.PlaidAccountDTO{{AccountID: env.plaidAcct, Name: "Plaid Checking", Type: "depository", Subtype: "checking", Balances: plaidBalances()}},
		Removed:    []plaid.RemovedTransactionDTO{{TransactionID: "ru", AccountID: env.plaidAcct}},
		NextCursor: "c1",
		HasMore:    false,
	})

	if res.PendingPrunedCount != 1 {
		t.Fatalf("PendingPrunedCount = %d, want 1", res.PendingPrunedCount)
	}
	var gone bool
	if err := env.adminPool.QueryRow(context.Background(), `
		SELECT NOT EXISTS(SELECT 1 FROM transactions WHERE id = $1)
	`, pendingID).Scan(&gone); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !gone {
		t.Fatal("expected unedited removed pending row to be deleted")
	}
	var merchant string
	if err := env.adminPool.QueryRow(context.Background(), `
		SELECT merchant_name FROM pending_unmerged_alerts WHERE workspace_id = $1 AND kind = 'PRUNED'
	`, env.wsID).Scan(&merchant); err != nil {
		t.Fatalf("query pruned alert: %v", err)
	}
	if merchant != "Corner Cafe" {
		t.Fatalf("pruned alert merchant = %q, want Corner Cafe", merchant)
	}
}

// TestPlaidSync_CrossProviderCutoverAndAdoption verifies SimpleFIN -> Plaid migration:
//   - Incoming POSTED transactions before feed_cutover_date are skipped.
//   - Overlapping POSTED transactions adopt existing SimpleFIN POSTED rows in place without
//     duplicating or overwriting categories/notes.
//   - Existing SimpleFIN PENDING rows are settled in place when Plaid reports them POSTED.
func TestPlaidSync_CrossProviderCutoverAndAdoption(t *testing.T) {
	env := setupPlaidTestEnv(t)
	ctx := context.Background()

	cutover := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	if _, err := env.adminPool.Exec(ctx, `
		UPDATE accounts SET feed_cutover_date = $2 WHERE id = $1
	`, env.acctID, cutover); err != nil {
		t.Fatalf("set feed_cutover_date: %v", err)
	}

	catID := uuid.New()
	if _, err := env.adminPool.Exec(ctx, `
		INSERT INTO categories (id, workspace_id, name, is_income, is_system)
		VALUES ($1, $2, 'Groceries', FALSE, FALSE)
	`, catID, env.wsID); err != nil {
		t.Fatalf("seed category: %v", err)
	}

	sfPostedID := uuid.New()
	if _, err := env.adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, user_notes, transaction_date, is_cleared
		) VALUES (
			$1, $2, $3, 'sf-posted-1', 'BANK_FEED', 'POSTED',
			-55.00, 'WHOLEFDS MKT', 'Whole Foods', $4, 'MANUAL', 'Dinner party', '2026-11-12', TRUE
		)
	`, sfPostedID, env.wsID, env.acctID, catID); err != nil {
		t.Fatalf("seed simplefin posted row: %v", err)
	}
	sfPendingID := env.seedPending(t, "sf-pending-1", "Coffee Roasters", 9.50, "2026-11-16",
		withCleanName("Coffee Roasters"), withManualCategory(catID))

	res := env.runSync(t, &plaid.TransactionsSyncResponse{
		Accounts: []plaid.PlaidAccountDTO{{AccountID: env.plaidAcct, Name: "Plaid Checking", Type: "depository", Subtype: "checking", Balances: plaidBalances()}},
		Added: []plaid.PlaidTransactionDTO{
			{
				TransactionID: "plaid-old-1",
				AccountID:     env.plaidAcct,
				Amount:        120.00,
				Date:          "2026-10-20",
				Name:          "Old Rent",
				Pending:       false,
			},
			{
				TransactionID: "plaid-overlap-1",
				AccountID:     env.plaidAcct,
				Amount:        55.00,
				Date:          "2026-11-13",
				Name:          "WHOLE FOODS MARKET",
				Pending:       false,
				PersonalFinanceCategory: &plaid.PersonalFinanceCategory{
					Primary: "FOOD_AND_DRINK",
				},
			},
			{
				TransactionID: "plaid-settle-1",
				AccountID:     env.plaidAcct,
				Amount:        9.50,
				Date:          "2026-11-17",
				Name:          "COFFEE ROASTERS",
				Pending:       false,
			},
			{
				TransactionID: "plaid-new-1",
				AccountID:     env.plaidAcct,
				Amount:        15.00,
				Date:          "2026-11-18",
				Name:          "Bookstore",
				Pending:       false,
			},
		},
		NextCursor: "c-migrated",
		HasMore:    false,
	})

	if res.SkippedCutoverCount != 1 {
		t.Fatalf("SkippedCutoverCount = %d, want 1", res.SkippedCutoverCount)
	}
	if res.AdoptedCount != 1 {
		t.Fatalf("AdoptedCount = %d, want 1", res.AdoptedCount)
	}
	if res.SettledCount != 1 {
		t.Fatalf("SettledCount = %d, want 1", res.SettledCount)
	}
	if res.AddedCount != 1 {
		t.Fatalf("AddedCount = %d, want 1", res.AddedCount)
	}

	var extID, notes string
	var pfc *string
	var gotCat uuid.UUID
	if err := env.adminPool.QueryRow(ctx, `
		SELECT external_transaction_id, user_notes, plaid_personal_finance_category, category_id
		FROM transactions WHERE id = $1
	`, sfPostedID).Scan(&extID, &notes, &pfc, &gotCat); err != nil {
		t.Fatalf("query adopted row: %v", err)
	}
	if extID != "plaid:plaid-overlap-1" || notes != "Dinner party" || gotCat != catID || pfc == nil || *pfc != "FOOD_AND_DRINK" {
		t.Fatalf("unexpected adopted row state: ext=%q notes=%q cat=%s pfc=%v", extID, notes, gotCat, pfc)
	}

	var settledExt, settledStatus string
	if err := env.adminPool.QueryRow(ctx, `
		SELECT external_transaction_id, status FROM transactions WHERE id = $1
	`, sfPendingID).Scan(&settledExt, &settledStatus); err != nil {
		t.Fatalf("query settled pending row: %v", err)
	}
	if settledExt != "plaid:plaid-settle-1" || settledStatus != "POSTED" {
		t.Fatalf("unexpected settled pending row state: ext=%q status=%q", settledExt, settledStatus)
	}
}
