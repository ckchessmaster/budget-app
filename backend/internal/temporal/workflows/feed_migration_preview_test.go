package workflows

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/plaid"
	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

func TestFeedMigrationPreviewWorkflowInputCarriesNoCredential(t *testing.T) {
	forbidden := []string{"token", "secret", "password", "credential", "accessurl", "access_url"}
	for _, typ := range []reflect.Type{
		reflect.TypeOf(FeedMigrationPreviewInput{}),
		reflect.TypeOf(activities.FeedMigrationPreviewActivityInput{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name)
			for _, bad := range forbidden {
				if strings.Contains(name, bad) {
					t.Fatalf("%s.%s looks like a credential; credentials must never enter Temporal workflow history", typ.Name(), typ.Field(i).Name)
				}
			}
		}
	}
}

func TestFeedMigrationPreviewWorkflow_PropagatesResult(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	wsID := uuid.New()
	userID := uuid.New()
	itemID := uuid.New()
	acctID := uuid.New()

	expected := &activities.FeedMigrationPreviewResult{
		TargetProvider: "plaid",
		PlaidItemID:    &itemID,
		Accounts: []activities.FeedMigrationAccountPreview{
			{
				SourceAccountID:        "plaid-acct-1",
				SourceName:             "Regions Checking",
				BudgetAccountID:        &acctID,
				CurrentProvider:        "simplefin",
				SkippedHistoricalCount: 4,
				AdoptedInPlaceCount:    2,
				SettledPendingCount:    1,
				NewInsertCount:         3,
			},
		},
	}

	var migrationActivities *activities.FeedMigrationActivities
	env.OnActivity(migrationActivities.PreviewFeedMigrationActivity, mock.Anything, mock.Anything).Return(expected, nil).Once()

	env.ExecuteWorkflow(FeedMigrationPreviewWorkflow, FeedMigrationPreviewInput{
		SyncScope:      temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		TargetProvider: "plaid",
		PlaidItemID:    &itemID,
		Mappings: []activities.FeedMigrationAccountMapping{
			{SourceAccountID: "plaid-acct-1", BudgetAccountID: &acctID},
		},
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var got *activities.FeedMigrationPreviewResult
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("failed to decode workflow result: %v", err)
	}
	if got.TargetProvider != "plaid" || len(got.Accounts) != 1 || got.Accounts[0].AdoptedInPlaceCount != 2 {
		t.Fatalf("unexpected preview result: %+v", got)
	}
}

type stubPreviewPlaidClient struct {
	syncPages []*plaid.TransactionsSyncResponse
	syncCalls int
}

func (s *stubPreviewPlaidClient) CreateLinkToken(_ context.Context, _ plaid.CreateLinkTokenRequest) (*plaid.CreateLinkTokenResponse, error) {
	return nil, nil
}
func (s *stubPreviewPlaidClient) ExchangePublicToken(_ context.Context, _ string) (*plaid.ExchangePublicTokenResponse, error) {
	return nil, nil
}
func (s *stubPreviewPlaidClient) GetAccounts(_ context.Context, _ string) (*plaid.AccountsGetResponse, error) {
	return &plaid.AccountsGetResponse{}, nil
}
func (s *stubPreviewPlaidClient) TransactionsSync(_ context.Context, _, _ string) (*plaid.TransactionsSyncResponse, error) {
	idx := s.syncCalls
	s.syncCalls++
	if idx < len(s.syncPages) {
		return s.syncPages[idx], nil
	}
	return &plaid.TransactionsSyncResponse{NextCursor: "c-end"}, nil
}
func (s *stubPreviewPlaidClient) RemoveItem(_ context.Context, _ string) error { return nil }
func (s *stubPreviewPlaidClient) GetWebhookVerificationKey(_ context.Context, _ string) (*plaid.WebhookVerificationKeyResponse, error) {
	return nil, nil
}

type stubPreviewSimpleFINClient struct {
	resp *simplefin.DataResponse
}

func (s *stubPreviewSimpleFINClient) ClaimSetupToken(_ context.Context, _ string) (string, error) {
	return "", nil
}
func (s *stubPreviewSimpleFINClient) FetchData(_ context.Context, _ string, _ time.Time) (*simplefin.DataResponse, error) {
	return s.resp, nil
}
func (s *stubPreviewSimpleFINClient) Probe(_ context.Context, _ string, _ simplefin.ProbeOptions) (*simplefin.ProbeResponse, error) {
	return nil, nil
}

func TestFeedMigrationPreviewWorkflow_PlaidDryRunDoesNotMutateDB(t *testing.T) {
	adminPool, appPool := openClaimTestDB(t)
	ctx := context.Background()

	wsID, userID := uuid.New(), uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Migration Preview WS')", wsID); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("create member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		// Deleting the workspace only nulls plaid_items.workspace_id; drop the row so the
		// globally unique plaid_item_id does not collide on the next run.
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM plaid_items WHERE plaid_item_id = 'plaid-item-regions'")
	})

	acctID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance)
		VALUES ($1, $2, 'sf-regions-1', 'Regions Checking', 'checking', 1000.00)
	`, acctID, wsID); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	catID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO categories (id, workspace_id, name, group_name)
		VALUES ($1, $2, 'Groceries', 'Everyday')
	`, catID, wsID); err != nil {
		t.Fatalf("seed category: %v", err)
	}

	// Existing SimpleFIN history: latest posted 2026-11-17 -> default cutover 2026-11-10.
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, transaction_date, is_cleared
		) VALUES
			($1, $2, 'sf-posted-1', 'BANK_FEED', 'POSTED', -42.00, 'PUBLIX #10', 'Publix', $3, 'MANUAL', '2026-11-17', TRUE),
			($1, $2, 'sf-pending-1', 'BANK_FEED', 'PENDING', -12.00, 'Coffee Bar', 'Coffee Bar', NULL, 'MANUAL', '2026-11-16', FALSE),
			($1, $2, 'sf-pending-unmatched', 'BANK_FEED', 'PENDING', -77.00, 'Hotel Deposit', 'Hotel Deposit', NULL, 'MANUAL', '2026-11-15', FALSE)
	`, wsID, acctID, catID); err != nil {
		t.Fatalf("seed transactions: %v", err)
	}

	vault := newClaimVault(t)
	sealedToken, err := vault.Encrypt("access-sandbox-regions")
	if err != nil {
		t.Fatalf("encrypt token: %v", err)
	}
	plaidItemID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO plaid_items (
			id, workspace_id, connected_by_user_id, plaid_item_id,
			access_token_encrypted, institution_id, institution_name, status
		) VALUES ($1, $2, $3, 'plaid-item-regions', $4, 'ins_regions', 'Regions Bank', 'active')
	`, plaidItemID, wsID, userID, sealedToken); err != nil {
		t.Fatalf("seed plaid_items: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO plaid_accounts (
			workspace_id, plaid_item_id, plaid_account_id, name, account_type, account_subtype, current_balance
		) VALUES ($1, $2, 'plaid-regions-chk', 'Regions Checking', 'depository', 'checking', 1025.00)
	`, wsID, plaidItemID); err != nil {
		t.Fatalf("seed plaid_accounts: %v", err)
	}

	liveBal := 1025.00
	stubPlaid := &stubPreviewPlaidClient{
		syncPages: []*plaid.TransactionsSyncResponse{
			{
				Accounts: []plaid.PlaidAccountDTO{{
					AccountID: "plaid-regions-chk",
					Name:      "Regions Checking",
					Type:      "depository",
					Subtype:   "checking",
					Balances:  plaid.PlaidBalances{Current: &liveBal},
				}},
				Added: []plaid.PlaidTransactionDTO{
					// Before cutover (2026-11-10) -> skipped historical
					{TransactionID: "p-hist", AccountID: "plaid-regions-chk", Amount: 50.00, Date: "2026-11-01", Name: "Electric Co", Pending: false},
					// Adopts sf-posted-1
					{TransactionID: "p-adopt", AccountID: "plaid-regions-chk", Amount: 42.00, Date: "2026-11-17", Name: "PUBLIX SUPERMARKET #10", Pending: false},
					// Settles sf-pending-1
					{TransactionID: "p-settle", AccountID: "plaid-regions-chk", Amount: 12.00, Date: "2026-11-18", Name: "COFFEE BAR", Pending: false},
					// Net-new insert
					{TransactionID: "p-new", AccountID: "plaid-regions-chk", Amount: 19.99, Date: "2026-11-19", Name: "Streaming Service", Pending: false},
				},
				NextCursor: "cursor-should-not-persist",
				HasMore:    false,
			},
		},
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivity(&activities.FeedMigrationActivities{
		Pool:            appPool,
		Vault:           vault,
		PlaidClient:     stubPlaid,
		SimpleFINClient: &stubPreviewSimpleFINClient{},
	})

	env.ExecuteWorkflow(FeedMigrationPreviewWorkflow, FeedMigrationPreviewInput{
		SyncScope:      temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		TargetProvider: "plaid",
		PlaidItemID:    &plaidItemID,
		Mappings: []activities.FeedMigrationAccountMapping{
			{SourceAccountID: "plaid-regions-chk", BudgetAccountID: &acctID},
		},
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected preview workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected preview workflow error: %v", err)
	}

	var res *activities.FeedMigrationPreviewResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(res.Accounts) != 1 {
		t.Fatalf("expected 1 account preview, got %d", len(res.Accounts))
	}
	ap := res.Accounts[0]
	if ap.EffectiveCutoverDate == nil || *ap.EffectiveCutoverDate != "2026-11-10" {
		t.Fatalf("EffectiveCutoverDate = %v, want 2026-11-10", ap.EffectiveCutoverDate)
	}
	if ap.SkippedHistoricalCount != 1 || ap.AdoptedInPlaceCount != 1 || ap.SettledPendingCount != 1 || ap.NewInsertCount != 1 {
		t.Fatalf("unexpected counts: %+v", ap)
	}
	if !ap.BalanceDiffers || ap.BalanceDelta == nil || *ap.BalanceDelta != "25.00" {
		t.Fatalf("expected balance delta 25.00, got differs=%v delta=%v", ap.BalanceDiffers, ap.BalanceDelta)
	}
	if len(ap.UnmatchedOldPending) != 1 || ap.UnmatchedOldPending[0].Merchant != "Hotel Deposit" {
		t.Fatalf("expected unmatched old pending Hotel Deposit, got %+v", ap.UnmatchedOldPending)
	}

	// Assert zero DB mutations occurred: sync_cursor is still NULL and transaction count is unchanged (3).
	var cursor *string
	if err := adminPool.QueryRow(ctx, `SELECT sync_cursor FROM plaid_items WHERE id = $1`, plaidItemID).Scan(&cursor); err != nil {
		t.Fatalf("query sync_cursor: %v", err)
	}
	if cursor != nil {
		t.Fatalf("dry-run preview must not persist sync_cursor, got %q", *cursor)
	}
	var txCount int
	if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM transactions WHERE workspace_id = $1`, wsID).Scan(&txCount); err != nil {
		t.Fatalf("count transactions: %v", err)
	}
	if txCount != 3 {
		t.Fatalf("dry-run preview must not mutate transactions, got count=%d", txCount)
	}
}
