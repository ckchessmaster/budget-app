package stripefc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stripe/stripe-go/v82"
)

type stubStripeClient struct {
	unsubscribed []string
	disconnected []string
	subscribed   []string
}

func (s *stubStripeClient) CreateCustomer(_ context.Context, _ uuid.UUID, _ string) (string, error) {
	return "cus_test", nil
}
func (s *stubStripeClient) CreateSession(_ context.Context, _ string) (*SessionResult, error) {
	return &SessionResult{ClientSecret: "fcse_test", PublishableKey: "pk_test"}, nil
}
func (s *stubStripeClient) SubscribeTransactions(_ context.Context, fcaID string) error {
	s.subscribed = append(s.subscribed, fcaID)
	return nil
}
func (s *stubStripeClient) DisconnectAccount(_ context.Context, fcaID string) error {
	s.disconnected = append(s.disconnected, fcaID)
	return nil
}
func (s *stubStripeClient) UnsubscribeTransactions(_ context.Context, fcaID string) error {
	s.unsubscribed = append(s.unsubscribed, fcaID)
	return nil
}
func (s *stubStripeClient) ListTransactions(_ context.Context, _ string, _ string) ([]TransactionDTO, error) {
	return nil, nil
}
func (s *stubStripeClient) GetAccountBalance(_ context.Context, _ string) (*BalanceSnapshot, error) {
	return nil, nil
}
func (s *stubStripeClient) RefreshBalance(_ context.Context, _ string) (*BalanceRefreshResult, error) {
	return &BalanceRefreshResult{Status: "pending"}, nil
}
func (s *stubStripeClient) ConstructWebhookEvent(_ []byte, _ string) (stripe.Event, error) {
	return stripe.Event{}, nil
}

type recordingStripeSyncWF struct {
	calls []uuid.UUID
}

func (r *recordingStripeSyncWF) StartAccountSync(_ context.Context, _ temporalinternal.SyncScope, stripeAccountID uuid.UUID) (string, error) {
	r.calls = append(r.calls, stripeAccountID)
	return "stripe-sync-wf-" + stripeAccountID.String(), nil
}

func openStripeTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
		t.Skipf("skipping stripefc db test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping stripefc db test: %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping stripefc db test: %v", err)
	}
	t.Cleanup(func() {
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool
}

func withStripeUserCtx(ctx context.Context, userID uuid.UUID) context.Context {
	return context.WithValue(ctx, middleware.UserIDKey, userID)
}

func TestCompleteLink_RelinksInPlaceAndPreservesMapping(t *testing.T) {
	adminPool, appPool := openStripeTestPools(t)
	ctx := context.Background()

	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Stripe Relink User', TRUE)
	`, userID, "stripe-relink-"+uuid.NewString()[:8]+"@example.com"); err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatal(err)
	}
	wsID := wsRes.WorkspaceID
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM platform_users WHERE user_id = $1", userID)
	})

	// The provisioner does not create a stripe quota row, so upsert one.
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_stripe_quotas (workspace_id, stripe_enabled, stripe_max_connections)
		VALUES ($1, TRUE, 5)
		ON CONFLICT (workspace_id) DO UPDATE
		SET stripe_enabled = TRUE, stripe_max_connections = 5
	`, wsID); err != nil {
		t.Fatal(err)
	}

	// stripe_fc_accounts.stripe_account_id is globally UNIQUE, so keep the fca ids
	// run-unique rather than fixed strings that leftover rows could collide with.
	oldFcaID := "fca_old_expired_" + uuid.NewString()[:8]
	newFcaID := "fca_new_relinked_" + uuid.NewString()[:8]

	// Seed a mapped, disconnected Stripe account — the "auth timed out" row.
	budgetAcctID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'Chase Checking', 'checking', 0, TRUE)
	`, budgetAcctID, wsID); err != nil {
		t.Fatal(err)
	}
	var oldRowID uuid.UUID
	if err := adminPool.QueryRow(ctx, `
		INSERT INTO stripe_fc_accounts (
			workspace_id, connected_by_user_id, budget_account_id, stripe_account_id,
			institution_name, display_name, last4, category, subcategory,
			status, subscribed_transactions, last_refresh_id, last_sync_status, last_sync_error
		)
		VALUES ($1, $2, $3, $4, 'Chase', 'Chase Total Checking', '1111',
		        'cash', 'checking', 'disconnected', TRUE, 'tr_123', 'ERROR', 'bank auth expired')
		RETURNING id
	`, wsID, userID, budgetAcctID, oldFcaID).Scan(&oldRowID); err != nil {
		t.Fatal(err)
	}

	client := &stubStripeClient{}
	syncWF := &recordingStripeSyncWF{}
	h := NewHandler(appPool, Config{Enabled: true}, client, syncWF)

	body := `{"accounts":[{"id":"` + newFcaID + `","institution_name":"Chase","display_name":"Chase Total Checking","last4":"1111","category":"cash","subcategory":"checking"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stripe/complete-link", bytes.NewReader([]byte(body))).
		WithContext(withStripeUserCtx(ctx, userID))
	rec := httptest.NewRecorder()
	h.CompleteLink(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("CompleteLink returned %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Accounts    []StripeAccountView `json:"accounts"`
		WorkflowIDs []string            `json:"workflow_ids"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Accounts) != 1 {
		t.Fatalf("expected 1 persisted account, got %d", len(resp.Accounts))
	}
	acct := resp.Accounts[0]
	if acct.ID != oldRowID {
		t.Fatalf("relink reused row id %s, want existing %s", acct.ID, oldRowID)
	}
	if acct.StripeAccountID != newFcaID {
		t.Fatalf("stripe_account_id = %q, want %q", acct.StripeAccountID, newFcaID)
	}
	if acct.BudgetAccountID == nil || *acct.BudgetAccountID != budgetAcctID {
		t.Fatalf("budget_account_id = %v, want preserved %s", acct.BudgetAccountID, budgetAcctID)
	}
	if acct.Status != "active" {
		t.Fatalf("status = %q, want active", acct.Status)
	}

	// Exactly one row for the workspace: no duplicate unmapped row was inserted.
	var rowCount int
	if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM stripe_fc_accounts WHERE workspace_id = $1`, wsID).Scan(&rowCount); err != nil {
		t.Fatal(err)
	}
	if rowCount != 1 {
		t.Fatalf("expected 1 stripe_fc_accounts row, got %d", rowCount)
	}

	// Sync workflow was kicked off for the relinked, mapped row.
	if len(syncWF.calls) != 1 || syncWF.calls[0] != oldRowID {
		t.Fatalf("sync workflow calls = %v, want [%s]", syncWF.calls, oldRowID)
	}
	if len(resp.WorkflowIDs) != 1 {
		t.Fatalf("workflow_ids = %v, want 1 entry", resp.WorkflowIDs)
	}

	// The superseded fca id was unsubscribed + disconnected at Stripe (best effort),
	// and the new one was subscribed.
	if len(client.unsubscribed) != 1 || client.unsubscribed[0] != oldFcaID {
		t.Fatalf("unsubscribed = %v, want [%s]", client.unsubscribed, oldFcaID)
	}
	if len(client.disconnected) != 1 || client.disconnected[0] != oldFcaID {
		t.Fatalf("disconnected = %v, want [%s]", client.disconnected, oldFcaID)
	}
	if len(client.subscribed) != 1 || client.subscribed[0] != newFcaID {
		t.Fatalf("subscribed = %v, want [%s]", client.subscribed, newFcaID)
	}

	// Cursor and sync state were reset on the relinked row.
	var lastRefreshID *string
	var lastSyncStatus string
	var lastSyncError *string
	var removedAt *time.Time
	if err := adminPool.QueryRow(ctx, `
		SELECT last_refresh_id, last_sync_status, last_sync_error, removed_at
		FROM stripe_fc_accounts WHERE id = $1
	`, oldRowID).Scan(&lastRefreshID, &lastSyncStatus, &lastSyncError, &removedAt); err != nil {
		t.Fatal(err)
	}
	if lastRefreshID != nil {
		t.Fatalf("last_refresh_id = %q, want NULL", *lastRefreshID)
	}
	if lastSyncStatus != "PENDING" {
		t.Fatalf("last_sync_status = %q, want PENDING", lastSyncStatus)
	}
	if lastSyncError != nil {
		t.Fatalf("last_sync_error = %q, want NULL", *lastSyncError)
	}
	if removedAt != nil {
		t.Fatalf("removed_at = %v, want NULL", removedAt)
	}
}

func TestCompleteLink_GenuinelyNewAccountStillInserts(t *testing.T) {
	adminPool, appPool := openStripeTestPools(t)
	ctx := context.Background()

	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Stripe New Account User', TRUE)
	`, userID, "stripe-new-"+uuid.NewString()[:8]+"@example.com"); err != nil {
		t.Fatal(err)
	}
	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatal(err)
	}
	wsID := wsRes.WorkspaceID
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM platform_users WHERE user_id = $1", userID)
	})
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_stripe_quotas (workspace_id, stripe_enabled, stripe_max_connections)
		VALUES ($1, TRUE, 5)
		ON CONFLICT (workspace_id) DO UPDATE
		SET stripe_enabled = TRUE, stripe_max_connections = 5
	`, wsID); err != nil {
		t.Fatal(err)
	}

	// stripe_fc_accounts.stripe_account_id is globally UNIQUE; keep run-unique ids.
	chkFcaID := "fca_chk_existing_" + uuid.NewString()[:8]
	savFcaID := "fca_sav_new_" + uuid.NewString()[:8]

	// An existing checking account at the bank; the incoming savings account has a
	// different last4 and must NOT be folded into it.
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO stripe_fc_accounts (
			workspace_id, connected_by_user_id, stripe_account_id,
			institution_name, display_name, last4, category, subcategory, status
		)
		VALUES ($1, $2, $3, 'Chase', 'Chase Total Checking', '1111', 'cash', 'checking', 'active')
	`, wsID, userID, chkFcaID); err != nil {
		t.Fatal(err)
	}

	client := &stubStripeClient{}
	h := NewHandler(appPool, Config{Enabled: true}, client, &recordingStripeSyncWF{})

	body := `{"accounts":[
		{"id":"` + chkFcaID + `","institution_name":"Chase","display_name":"Chase Total Checking","last4":"1111","category":"cash","subcategory":"checking"},
		{"id":"` + savFcaID + `","institution_name":"Chase","display_name":"Chase Premier Savings","last4":"2222","category":"cash","subcategory":"savings"}
	]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stripe/complete-link", bytes.NewReader([]byte(body))).
		WithContext(withStripeUserCtx(ctx, userID))
	rec := httptest.NewRecorder()
	h.CompleteLink(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("CompleteLink returned %d: %s", rec.Code, rec.Body.String())
	}

	var rowCount int
	if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM stripe_fc_accounts WHERE workspace_id = $1`, wsID).Scan(&rowCount); err != nil {
		t.Fatal(err)
	}
	if rowCount != 2 {
		t.Fatalf("expected 2 stripe_fc_accounts rows, got %d", rowCount)
	}
	var savFca string
	if err := adminPool.QueryRow(ctx, `
		SELECT stripe_account_id FROM stripe_fc_accounts WHERE workspace_id = $1 AND subcategory = 'savings'
	`, wsID).Scan(&savFca); err != nil {
		t.Fatal(err)
	}
	if savFca != savFcaID {
		t.Fatalf("savings row stripe_account_id = %q, want %q", savFca, savFcaID)
	}
	// Nothing was superseded: no disconnects/unsubscribes happened.
	if len(client.disconnected) != 0 || len(client.unsubscribed) != 0 {
		t.Fatalf("expected no teardown, disconnected=%v unsubscribed=%v", client.disconnected, client.unsubscribed)
	}
}
