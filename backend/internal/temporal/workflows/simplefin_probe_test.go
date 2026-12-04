package workflows

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
)

func TestSimpleFINProbeWorkflowInputCarriesNoCredential(t *testing.T) {
	forbidden := []string{"token", "secret", "password", "credential", "accessurl", "access_url"}
	for _, typ := range []reflect.Type{
		reflect.TypeOf(SimpleFINProbeInput{}),
		reflect.TypeOf(activities.SimpleFINProbeActivityInput{}),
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

func TestSimpleFINProbeWorkflowComparesBridgeAgainstDB(t *testing.T) {
	adminPool, appPool := openClaimTestDB(t)
	ctx := context.Background()

	wsID, userID := uuid.New(), uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Probe WS')", wsID); err != nil {
		t.Fatalf("failed to create workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to create member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM simplefin_connections WHERE workspace_id = $1", wsID)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	// Seed two linked accounts: one that will be returned by the bridge with a newer tx & balance delta,
	// and one that is missing from the bridge response.
	acct1ID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance)
		VALUES ($1, $2, 'ext-regions-1', 'Regions Checking', 'checking', 400.00)
	`, acct1ID, wsID); err != nil {
		t.Fatalf("failed to seed account 1: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, transaction_date, status)
		VALUES ($1, $2, -15.00, 'OLD TX', '2026-10-01', 'POSTED')
	`, wsID, acct1ID); err != nil {
		t.Fatalf("failed to seed tx: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance)
		VALUES ($1, $2, 'ext-gone-2', 'Closed Card', 'credit_card', -25.00)
	`, uuid.New(), wsID); err != nil {
		t.Fatalf("failed to seed account 2: %v", err)
	}

	var calls atomic.Int32
	newerUnix := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC).Unix()
	balUnix := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).Unix()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		user, pass, ok := r.BasicAuth()
		if !ok || user != "probeuser" || pass != "probesecret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"errors": ["Regions: MFA required"],
			"accounts": [
				{
					"id": "ext-regions-1",
					"name": "Regions Checking",
					"currency": "USD",
					"balance": "525.50",
					"balance-date": %d,
					"org": {"name": "Regions Bank"},
					"transactions": [
						{"id": "tx-new", "posted": %d, "amount": "-10.00", "description": "Fresh Coffee", "pending": false}
					]
				},
				{
					"id": "ext-unlinked-3",
					"name": "New Savings",
					"currency": "USD",
					"balance": "1000.00"
				}
			]
		}`, balUnix, newerUnix)
	}))
	defer srv.Close()

	vault := newClaimVault(t)
	accessURL := "http://probeuser:probesecret@" + strings.TrimPrefix(srv.URL, "http://") + "/bridge"
	sealed, err := vault.Encrypt(accessURL)
	if err != nil {
		t.Fatalf("failed to seal access URL: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO simplefin_connections (workspace_id, encrypted_claim_token, encrypted_access_url)
		VALUES ($1, 'sealed-claim', $2)
	`, wsID, sealed); err != nil {
		t.Fatalf("failed to seed connection: %v", err)
	}

	bankActs := &activities.BankActivities{
		Pool:   appPool,
		Client: simplefin.NewClient(srv.Client()),
		Vault:  vault,
		Now:    func() time.Time { return time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC) },
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivity(bankActs)
	env.ExecuteWorkflow(SimpleFINProbeWorkflow, SimpleFINProbeInput{
		SyncScope:    temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Mode:         simplefin.ProbeModeFull,
		LookbackDays: 30,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("bridge called %d times, want 1", got)
	}

	var res activities.SimpleFINProbeResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("failed to decode workflow result: %v", err)
	}
	if res.HTTPStatus != http.StatusOK {
		t.Fatalf("http_status = %d, want 200", res.HTTPStatus)
	}
	if strings.Contains(res.RequestURL, "probeuser") || strings.Contains(res.RequestURL, "probesecret") {
		t.Fatalf("RequestURL leaked credentials: %s", res.RequestURL)
	}
	if len(res.BridgeErrors) != 1 || res.BridgeErrors[0] != "Regions: MFA required" {
		t.Fatalf("bridge_errors = %+v, want Regions MFA warning", res.BridgeErrors)
	}
	if len(res.Accounts) != 3 {
		t.Fatalf("accounts count = %d, want 3 (linked, missing_from_bridge, unlinked)", len(res.Accounts))
	}

	byID := make(map[string]activities.SimpleFINProbeAccountComparison, len(res.Accounts))
	for _, a := range res.Accounts {
		byID[a.ExternalAccountID] = a
	}

	r1 := byID["ext-regions-1"]
	if !r1.Linked || !r1.BalanceDiffers || !r1.BridgeHasNewerTx || r1.BridgeTxCount != 1 {
		t.Fatalf("unexpected ext-regions-1 comparison: %+v", r1)
	}
	r2 := byID["ext-gone-2"]
	if !r2.Linked || !r2.MissingFromBridge {
		t.Fatalf("unexpected ext-gone-2 comparison: %+v", r2)
	}
	r3 := byID["ext-unlinked-3"]
	if r3.Linked || r3.MissingFromBridge {
		t.Fatalf("unexpected ext-unlinked-3 comparison: %+v", r3)
	}

	// Verify read-only guarantee: DB account balance must remain untouched (400.00).
	var dbBal string
	if err := adminPool.QueryRow(ctx, `SELECT current_balance::text FROM accounts WHERE id = $1`, acct1ID).Scan(&dbBal); err != nil {
		t.Fatalf("failed to query account balance: %v", err)
	}
	if dbBal != "400.00" {
		t.Fatalf("probe mutated account balance to %s, want 400.00", dbBal)
	}
}

func TestSimpleFINProbeWorkflowDoesNotRetryOnHTTP429(t *testing.T) {
	adminPool, appPool := openClaimTestDB(t)
	ctx := context.Background()

	wsID, userID := uuid.New(), uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Probe 429 WS')", wsID); err != nil {
		t.Fatalf("failed to create workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to create member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM simplefin_connections WHERE workspace_id = $1", wsID)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "300")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("daily limit reached"))
	}))
	defer srv.Close()

	vault := newClaimVault(t)
	accessURL := "http://u:p@" + strings.TrimPrefix(srv.URL, "http://") + "/bridge"
	sealed, err := vault.Encrypt(accessURL)
	if err != nil {
		t.Fatalf("failed to seal access URL: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO simplefin_connections (workspace_id, encrypted_claim_token, encrypted_access_url)
		VALUES ($1, 'sealed-claim', $2)
	`, wsID, sealed); err != nil {
		t.Fatalf("failed to seed connection: %v", err)
	}

	bankActs := &activities.BankActivities{
		Pool:   appPool,
		Client: simplefin.NewClient(srv.Client()),
		Vault:  vault,
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivity(bankActs)
	env.ExecuteWorkflow(SimpleFINProbeWorkflow, SimpleFINProbeInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Mode:      simplefin.ProbeModeBalancesOnly,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("bridge called %d times, want 1", got)
	}

	var res activities.SimpleFINProbeResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("failed to decode workflow result: %v", err)
	}
	if res.HTTPStatus != http.StatusTooManyRequests || res.RetryAfterSeconds != 300 {
		t.Fatalf("status=%d retry_after=%d, want 429/300", res.HTTPStatus, res.RetryAfterSeconds)
	}
}
