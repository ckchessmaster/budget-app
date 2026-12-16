package activities

import (
	"context"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/stripefc"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStripeSyncClient struct {
	stripefc.Client
	txs          []stripefc.TransactionDTO
	refreshRes   *stripefc.BalanceRefreshResult
	refreshErr   error
	refreshCalls int
}

func (f *fakeStripeSyncClient) ListTransactions(_ context.Context, _ string, _ string) ([]stripefc.TransactionDTO, error) {
	return f.txs, nil
}

func (f *fakeStripeSyncClient) RefreshBalance(_ context.Context, _ string) (*stripefc.BalanceRefreshResult, error) {
	f.refreshCalls++
	if f.refreshErr != nil {
		return nil, f.refreshErr
	}
	return f.refreshRes, nil
}

func TestStripeCountsTowardBalance(t *testing.T) {
	anchor := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

	assert.True(t, stripeCountsTowardBalance(anchor.Add(-24*time.Hour), nil))
	assert.False(t, stripeCountsTowardBalance(anchor.Add(-1*time.Second), &anchor))
	assert.False(t, stripeCountsTowardBalance(anchor, &anchor))
	assert.True(t, stripeCountsTowardBalance(anchor.Add(1*time.Second), &anchor))
}

func TestStripeSyncBalanceAnchor_DB_RLS(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	defer adminPool.Close()
	defer appPool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	userID := uuid.New()
	prov := workspace.NewProvisioner()
	res, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	require.NoError(t, err)
	wsID := res.WorkspaceID
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	}()

	budgetAcctID := uuid.New()
	stripeAcctUUID := uuid.New()
	fcaID := "fca_test_" + stripeAcctUUID.String()[:8]
	anchor := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspace_stripe_quotas (workspace_id, stripe_enabled, stripe_max_connections)
		VALUES ($1, TRUE, 1)
	`, wsID)
	require.NoError(t, err)

	_, err = adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'Checking', 'checking', 5000.00, TRUE)
	`, budgetAcctID, wsID)
	require.NoError(t, err)

	_, err = adminPool.Exec(ctx, `
		INSERT INTO stripe_fc_accounts (
			id, workspace_id, connected_by_user_id, budget_account_id,
			stripe_account_id, institution_name, display_name, category, subcategory,
			status, last_known_balance, last_balance_as_of
		)
		VALUES ($1, $2, $3, $4, $5, 'Test Bank', 'Checking', 'cash', 'checking', 'active', 5000.00, $6)
	`, stripeAcctUUID, wsID, userID, budgetAcctID, fcaID, anchor)
	require.NoError(t, err)

	fakeClient := &fakeStripeSyncClient{
		txs: []stripefc.TransactionDTO{
			{
				ID:           "fctx_pre_" + stripeAcctUUID.String()[:8],
				AccountID:    fcaID,
				Amount:       -10000, // -$100.00 before anchor (already reflected in $5000.00)
				Currency:     "usd",
				Description:  "Pre-Anchor Purchase",
				Status:       "posted",
				TransactedAt: anchor.Add(-2 * time.Hour).Unix(),
				PostedAt:     anchor.Add(-1 * time.Hour).Unix(),
			},
			{
				ID:           "fctx_post_" + stripeAcctUUID.String()[:8],
				AccountID:    fcaID,
				Amount:       -4550, // -$45.50 after anchor
				Currency:     "usd",
				Description:  "Post-Anchor Coffee",
				Status:       "posted",
				TransactedAt: anchor.Add(1 * time.Hour).Unix(),
				PostedAt:     anchor.Add(2 * time.Hour).Unix(),
			},
		},
		refreshRes: &stripefc.BalanceRefreshResult{
			Status: "succeeded",
			Snapshot: &stripefc.BalanceSnapshot{
				LedgerBalance: decimal.RequireFromString("4960.00"),
				AsOf:          anchor.Add(24 * time.Hour),
				Currency:      "usd",
			},
		},
	}

	acts := &StripeActivities{
		Pool:   appPool,
		Client: fakeClient,
		Now:    func() time.Time { return anchor.Add(24 * time.Hour) },
	}
	scope := temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}

	syncRes, err := acts.SyncStripeAccountActivity(ctx, SyncStripeAccountInput{
		SyncScope:       scope,
		StripeAccountID: stripeAcctUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, syncRes.AddedCount)

	var bal decimal.Decimal
	err = adminPool.QueryRow(ctx, `SELECT current_balance FROM accounts WHERE id = $1`, budgetAcctID).Scan(&bal)
	require.NoError(t, err)
	assert.True(t, bal.Equal(decimal.RequireFromString("4954.50")), "got %s, want 4954.50", bal)

	// Monthly refresh updates balance and sets last_balance_refreshed_at.
	refRes, err := acts.RefreshStripeBalanceActivity(ctx, RefreshStripeBalanceInput{
		SyncScope:       scope,
		StripeAccountID: stripeAcctUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, "refreshed", refRes.Status)
	assert.Equal(t, 1, fakeClient.refreshCalls)

	err = adminPool.QueryRow(ctx, `SELECT current_balance FROM accounts WHERE id = $1`, budgetAcctID).Scan(&bal)
	require.NoError(t, err)
	assert.True(t, bal.Equal(decimal.RequireFromString("4960.00")), "got %s, want 4960.00", bal)

	// Immediate second refresh without Force is skipped by 25-day dedup guard.
	refRes2, err := acts.RefreshStripeBalanceActivity(ctx, RefreshStripeBalanceInput{
		SyncScope:       scope,
		StripeAccountID: stripeAcctUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, "skipped_recent", refRes2.Status)
	assert.Equal(t, 1, fakeClient.refreshCalls)

	// Exactly one billable month_end refresh event should be recorded (dedup-skipped call must not record).
	var refreshEventCount int
	var refreshSource string
	var unitCostCents int
	err = adminPool.QueryRow(ctx, `
		SELECT COUNT(*), MIN(source), MIN(unit_cost_cents)
		FROM stripe_balance_refresh_events
		WHERE workspace_id = $1
	`, wsID).Scan(&refreshEventCount, &refreshSource, &unitCostCents)
	require.NoError(t, err)
	assert.Equal(t, 1, refreshEventCount)
	assert.Equal(t, "month_end", refreshSource)
	assert.Equal(t, 10, unitCostCents)
}
