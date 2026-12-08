package notifications

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/budget"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestComputeBurnRatio(t *testing.T) {
	cases := []struct {
		name     string
		spent    string
		budget   string
		wantOver bool
	}{
		{"below threshold 79.99%", "79.99", "100.00", false},
		{"exact threshold 80.00%", "80.00", "100.00", true},
		{"above threshold 82%", "82.00", "100.00", true},
		{"overspent 125%", "125.00", "100.00", true},
		{"zero budget does not alert", "50.00", "0.00", false},
		{"negative budget does not alert", "50.00", "-10.00", false},
		{"zero spend does not alert", "0.00", "100.00", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spent := decimal.RequireFromString(tc.spent)
			budget := decimal.RequireFromString(tc.budget)
			_, got := ComputeBurnRatio(spent, budget)
			if got != tc.wantOver {
				t.Fatalf("ComputeBurnRatio(%s, %s) exceeded = %v, want %v", tc.spent, tc.budget, got, tc.wantOver)
			}
		})
	}
}

func TestEvaluateSpendingVelocityCandidatesPerCategoryConfig(t *testing.T) {
	disabledID := uuid.New()
	customLowID := uuid.New()
	customHighID := uuid.New()
	defaultID := uuid.New()

	categories := []budget.CategoryBudgetView{
		{
			ID:                      disabledID,
			Name:                    "Rent",
			EffectiveTarget:         decimal.RequireFromString("2000.00"),
			SpentCleared:            decimal.RequireFromString("2000.00"),
			BudgetAlertEnabled:      false,
			BudgetAlertThresholdPct: 80,
		},
		{
			ID:                      customLowID,
			Name:                    "Coffee",
			EffectiveTarget:         decimal.RequireFromString("100.00"),
			SpentCleared:            decimal.RequireFromString("50.00"),
			BudgetAlertEnabled:      true,
			BudgetAlertThresholdPct: 50,
		},
		{
			ID:                      customHighID,
			Name:                    "Groceries",
			EffectiveTarget:         decimal.RequireFromString("100.00"),
			SpentCleared:            decimal.RequireFromString("90.00"),
			BudgetAlertEnabled:      true,
			BudgetAlertThresholdPct: 100,
		},
		{
			ID:                      defaultID,
			Name:                    "Dining",
			EffectiveTarget:         decimal.RequireFromString("100.00"),
			SpentCleared:            decimal.RequireFromString("80.00"),
			BudgetAlertEnabled:      true,
			BudgetAlertThresholdPct: 0, // falls back to 80%
		},
	}

	cands := EvaluateSpendingVelocityCandidates(categories)
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %d: %+v", len(cands), cands)
	}
	if cands[0].CategoryID != customLowID || cands[1].CategoryID != defaultID {
		t.Fatalf("unexpected candidates: %+v", cands)
	}
}

func TestDaysUntilStatementDue(t *testing.T) {
	cases := []struct {
		name   string
		now    time.Time
		dueDay int
		want   int
		wantOK bool
	}{
		{"invalid day 0", time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC), 0, 0, false},
		{"invalid day 32", time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC), 32, 0, false},
		{"due today", time.Date(2026, 5, 10, 15, 30, 0, 0, time.UTC), 10, 0, true},
		{"due in 5 days", time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC), 15, 5, true},
		{"due in 6 days", time.Date(2026, 5, 10, 8, 0, 0, 0, time.UTC), 16, 6, true},
		{"month wrap", time.Date(2026, 5, 29, 8, 0, 0, 0, time.UTC), 2, 4, true},
		{"year wrap", time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC), 2, 4, true},
		{"non-leap feb clamp 31->28", time.Date(2026, 2, 25, 8, 0, 0, 0, time.UTC), 31, 3, true},
		{"leap feb clamp 31->29", time.Date(2024, 2, 25, 8, 0, 0, 0, time.UTC), 31, 4, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DaysUntilStatementDue(tc.now, tc.dueDay)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("DaysUntilStatementDue(%v, %d) = (%d, %v), want (%d, %v)", tc.now, tc.dueDay, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestEvaluateStatementDueCandidates(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	dueIn3 := 13
	dueIn5 := 15
	dueIn6 := 16

	accounts := []account.Account{
		{
			ID:             uuid.New(),
			Name:           "Main Checking",
			Type:           account.Checking,
			CurrentBalance: decimal.RequireFromString("500.00"),
			IsOnBudget:     true,
		},
		{
			ID:             uuid.New(),
			Name:           "Off-Budget Checking",
			Type:           account.Checking,
			CurrentBalance: decimal.RequireFromString("5000.00"),
			IsOnBudget:     false,
		},
		{
			ID:              uuid.New(),
			Name:            "Chase Sapphire",
			Type:            account.CreditCard,
			CardMode:        account.PayInFull,
			IsOnBudget:      true,
			CurrentBalance:  decimal.RequireFromString("-650.00"),
			StatementDueDay: &dueIn3,
		},
		{
			ID:              uuid.New(),
			Name:            "Covered Card",
			Type:            account.CreditCard,
			CardMode:        account.PayInFull,
			IsOnBudget:      true,
			CurrentBalance:  decimal.RequireFromString("-450.00"),
			StatementDueDay: &dueIn5,
		},
		{
			ID:              uuid.New(),
			Name:            "Too Far Out",
			Type:            account.CreditCard,
			CardMode:        account.PayInFull,
			IsOnBudget:      true,
			CurrentBalance:  decimal.RequireFromString("-900.00"),
			StatementDueDay: &dueIn6,
		},
		{
			ID:              uuid.New(),
			Name:            "Revolver Card",
			Type:            account.CreditCard,
			CardMode:        account.DebtPaydown,
			IsOnBudget:      true,
			CurrentBalance:  decimal.RequireFromString("-2000.00"),
			StatementDueDay: &dueIn3,
		},
		{
			ID:              uuid.New(),
			Name:            "No Due Day",
			Type:            account.CreditCard,
			CardMode:        account.PayInFull,
			IsOnBudget:      true,
			CurrentBalance:  decimal.RequireFromString("-900.00"),
			StatementDueDay: nil,
		},
	}

	cands := EvaluateStatementDueCandidates(accounts, now)
	if len(cands) != 1 {
		t.Fatalf("expected 1 statement alert candidate, got %d: %+v", len(cands), cands)
	}
	if cands[0].AccountName != "Chase Sapphire" || cands[0].DaysUntilDue != 3 {
		t.Fatalf("unexpected candidate: %+v", cands[0])
	}
	if cands[0].CheckingBalance.StringFixed(2) != "500.00" || cands[0].StatementBalance.StringFixed(2) != "650.00" {
		t.Fatalf("unexpected balances in candidate: %+v", cands[0])
	}
}

type recordingPushService struct {
	enabled bool
	mu      sync.Mutex
	sent    []NotificationPayload
	sendErr error
}

func (r *recordingPushService) Enabled() bool     { return r.enabled }
func (r *recordingPushService) PublicKey() string { return "pub" }
func (r *recordingPushService) Subscribe(context.Context, uuid.UUID, PushSubscriptionDTO) error {
	return nil
}
func (r *recordingPushService) Unsubscribe(context.Context, uuid.UUID, string) error {
	return nil
}
func (r *recordingPushService) SendNotification(_ context.Context, _ uuid.UUID, payload NotificationPayload) error {
	if r.sendErr != nil {
		return r.sendErr
	}
	r.mu.Lock()
	r.sent = append(r.sent, payload)
	r.mu.Unlock()
	return nil
}

func TestEvaluator_SpendingVelocityAndCooldownIntegration(t *testing.T) {
	adminPool, appPool := openTestPools(t)
	ctx := context.Background()

	wsID := uuid.New()
	userID := uuid.New()
	userB := uuid.New()

	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Notif Eval WS')", wsID); err != nil {
		t.Fatalf("failed to seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to seed member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM push_subscriptions WHERE user_id IN ($1, $2)", userID, userB)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	var checkingID, offBudgetID, catDiningID, catGroceryID uuid.UUID
	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Checking', 'checking', 2000.00, TRUE)
			RETURNING id
		`, wsID).Scan(&checkingID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'OffBudget', 'checking', 5000.00, FALSE)
			RETURNING id
		`, wsID).Scan(&offBudgetID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO categories (workspace_id, name, group_name, monthly_budget, sort_order)
			VALUES ($1, 'Dining', 'Fun', 100.00, 1)
			RETURNING id
		`, wsID).Scan(&catDiningID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO categories (workspace_id, name, group_name, monthly_budget, sort_order)
			VALUES ($1, 'Groceries', 'Food', 100.00, 2)
			RETURNING id
		`, wsID).Scan(&catGroceryID); err != nil {
			return err
		}

		// 1) Dining: $82.00 spend on on-budget checking (82% -> triggers).
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, category_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, 'MANUAL_OFFLINE', 'POSTED', -82.00, 'Bistro', '2026-05-10', TRUE)
		`, wsID, checkingID, catDiningID); err != nil {
			return err
		}

		// 2) Groceries: $90 on off-budget account + $90 linked transfer on on-budget account (must be excluded!).
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, category_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, 'MANUAL_OFFLINE', 'POSTED', -90.00, 'OffBudget Store', '2026-05-10', TRUE)
		`, wsID, offBudgetID, catGroceryID); err != nil {
			return err
		}
		txA := uuid.New()
		txB := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, category_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, $4, 'BANK_FEED', 'POSTED', -90.00, 'Xfer Out', '2026-05-10', TRUE),
			       ($5, $2, $6, NULL, 'BANK_FEED', 'POSTED', 90.00, 'Xfer In', '2026-05-10', TRUE)
		`, txA, wsID, checkingID, catGroceryID, txB, offBudgetID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET transfer_linked_transaction_id = $2 WHERE id = $1`, txA, txB); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("failed to seed test data: %v", err)
	}

	// Real WebPushService against mock httptest server to verify encrypted delivery end-to-end.
	var mu sync.Mutex
	var pushDeliveries int
	pushSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pushDeliveries++
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer pushSrv.Close()

	cfg := generateTestVAPIDConfig(t, "mailto:alerts@example.com")
	pushSvc := NewWebPushService(appPool, cfg, pushSrv.Client())
	p256dh, auth := generateTestClientKeys(t)
	if err := pushSvc.Subscribe(ctx, userID, PushSubscriptionDTO{
		Endpoint: pushSrv.URL + "/device1",
		P256dh:   p256dh,
		Auth:     auth,
	}); err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}

	currentTime := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	eval := NewEvaluator(appPool, pushSvc).WithClock(func() time.Time { return currentTime })

	// Cross-tenant isolation: userB evaluating wsID must send 0 alerts.
	resB, err := eval.EvaluateWorkspace(ctx, wsID, userB)
	if err != nil {
		t.Fatalf("cross-tenant EvaluateWorkspace returned error: %v", err)
	}
	if resB.TotalSent() != 0 {
		t.Fatalf("cross-tenant EvaluateWorkspace sent %d alerts, want 0", resB.TotalSent())
	}

	// Disabled push service must no-op cleanly.
	disabledEval := NewEvaluator(appPool, NewWebPushService(appPool, VAPIDConfig{}, pushSrv.Client())).
		WithClock(func() time.Time { return currentTime })
	resDisabled, err := disabledEval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil || resDisabled.TotalSent() != 0 {
		t.Fatalf("disabled EvaluateWorkspace = (%+v, %v), want zero/nil", resDisabled, err)
	}

	// First evaluation at 82% Dining spend -> dispatches 1 spending alert.
	res1, err := eval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #1 failed: %v", err)
	}
	if res1.SpendingAlertsSent != 1 || res1.StatementAlertsSent != 0 || res1.SuppressedByCooldown != 0 {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// Second charge 1 hour later -> suppressed by 24h cooldown.
	currentTime = currentTime.Add(1 * time.Hour)
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, category_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, 'MANUAL_OFFLINE', 'POSTED', -10.00, 'Cafe', '2026-05-10', TRUE)
		`, wsID, checkingID, catDiningID)
		return err
	}); err != nil {
		t.Fatalf("failed to insert second charge: %v", err)
	}

	res2, err := eval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #2 failed: %v", err)
	}
	if res2.SpendingAlertsSent != 0 || res2.SuppressedByCooldown != 1 {
		t.Fatalf("expected cooldown suppression after 1h, got %+v", res2)
	}

	// 24 hours + 1 minute after original send -> cooldown expired -> dispatches again.
	currentTime = time.Date(2026, 5, 11, 12, 1, 0, 0, time.UTC)
	res3, err := eval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #3 failed: %v", err)
	}
	if res3.SpendingAlertsSent != 1 || res3.SuppressedByCooldown != 0 {
		t.Fatalf("expected alert after 24h cooldown expiry, got %+v", res3)
	}

	mu.Lock()
	deliveries := pushDeliveries
	mu.Unlock()
	if deliveries != 2 {
		t.Fatalf("expected 2 encrypted push deliveries total, got %d", deliveries)
	}
}

func TestEvaluator_StatementDueAndFailureReleaseIntegration(t *testing.T) {
	adminPool, appPool := openTestPools(t)
	ctx := context.Background()

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Statement Eval WS')", wsID); err != nil {
		t.Fatalf("failed to seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to seed member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	var checkingID, cardID uuid.UUID
	dueDay := 14
	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Primary Checking', 'checking', 300.00, TRUE)
			RETURNING id
		`, wsID).Scan(&checkingID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget, card_mode, statement_due_day)
			VALUES ($1, 'Amex Gold', 'credit_card', -550.00, TRUE, 'PAY_IN_FULL', $2)
			RETURNING id
		`, wsID, dueDay).Scan(&cardID)
	})
	if err != nil {
		t.Fatalf("failed to seed accounts: %v", err)
	}

	now := time.Date(2026, 5, 10, 9, 0, 0, 0, time.UTC)

	// 1) Total push delivery failure releases cooldown so retry succeeds.
	failingPush := &recordingPushService{enabled: true, sendErr: errors.New("push endpoint 502")}
	failingEval := NewEvaluator(appPool, failingPush).WithClock(func() time.Time { return now })
	resFail, err := failingEval.EvaluateWorkspace(ctx, wsID, userID)
	if err == nil {
		t.Fatalf("expected push delivery error")
	}
	if resFail.TotalSent() != 0 {
		t.Fatalf("expected 0 sent on failure, got %+v", resFail)
	}

	// Verify cooldown row was rolled back/deleted.
	var cooldownCount int
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT COUNT(*) FROM notification_cooldowns WHERE workspace_id = $1", wsID).Scan(&cooldownCount)
	}); err != nil {
		t.Fatalf("failed to count cooldowns: %v", err)
	}
	if cooldownCount != 0 {
		t.Fatalf("expected cooldown release after total push failure, got %d rows", cooldownCount)
	}

	// 2) Next attempt with healthy push service dispatches statement due alert.
	healthyPush := &recordingPushService{enabled: true}
	healthyEval := NewEvaluator(appPool, healthyPush).WithClock(func() time.Time { return now })
	resOK, err := healthyEval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("healthy EvaluateWorkspace failed: %v", err)
	}
	if resOK.StatementAlertsSent != 1 || len(healthyPush.sent) != 1 {
		t.Fatalf("expected 1 statement alert sent, got res=%+v sent=%d", resOK, len(healthyPush.sent))
	}

	// 3) Within 24h cooldown -> suppressed.
	healthyEvalLater := NewEvaluator(appPool, healthyPush).WithClock(func() time.Time { return now.Add(2 * time.Hour) })
	resSuppressed, err := healthyEvalLater.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("suppressed EvaluateWorkspace failed: %v", err)
	}
	if resSuppressed.StatementAlertsSent != 0 || resSuppressed.SuppressedByCooldown != 1 {
		t.Fatalf("expected suppression within 24h, got %+v", resSuppressed)
	}

	// 4) Once checking covers statement balance after cooldown expires -> 0 alerts.
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE accounts SET current_balance = 600.00 WHERE id = $1", checkingID)
		return err
	}); err != nil {
		t.Fatalf("failed to top up checking: %v", err)
	}

	healthyEvalCovered := NewEvaluator(appPool, healthyPush).WithClock(func() time.Time { return now.Add(25 * time.Hour) })
	resCovered, err := healthyEvalCovered.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("covered EvaluateWorkspace failed: %v", err)
	}
	if resCovered.TotalSent() != 0 || resCovered.SuppressedByCooldown != 0 {
		t.Fatalf("expected no alert once checking >= statement, got %+v", resCovered)
	}
}

func TestEvaluateSyncWarningCandidatesAndPayloads(t *testing.T) {
	wsID := uuid.New()
	cands := EvaluateSyncWarningCandidates(wsID, []string{
		"Connection to Regions Bank may need attention. Auth required",
		"  connection to regions bank may need attention. auth required ",
		"",
		"Rate limit exceeded (429)",
		"Provider temporarily unavailable",
	})
	if len(cands) != 3 {
		t.Fatalf("expected 3 deduplicated candidates, got %d: %+v", len(cands), cands)
	}

	authPayload := buildSyncWarningPayload(cands[0])
	if authPayload.URL != "/settings#bank" {
		t.Fatalf("authPayload.URL = %q, want /settings#bank", authPayload.URL)
	}
	if !strings.Contains(authPayload.Body, "Auth required") || !strings.Contains(authPayload.Body, "SimpleFIN Bridge") {
		t.Fatalf("expected auth instructions in payload body, got %q", authPayload.Body)
	}

	ratePayload := buildSyncWarningPayload(cands[1])
	if !strings.Contains(ratePayload.Body, "rate-limited") || !strings.Contains(ratePayload.Body, "Sync Now") {
		t.Fatalf("expected rate-limit instructions in payload body, got %q", ratePayload.Body)
	}

	genericPayload := buildSyncWarningPayload(cands[2])
	if !strings.Contains(genericPayload.Body, "Settings → Bank Connection") {
		t.Fatalf("expected generic instructions in payload body, got %q", genericPayload.Body)
	}
}

func TestEvaluator_SyncWarningsAndCooldownIntegration(t *testing.T) {
	adminPool, appPool := openTestPools(t)
	ctx := context.Background()

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Sync Warning WS')", wsID); err != nil {
		t.Fatalf("failed to seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to seed member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO simplefin_connections (workspace_id, encrypted_claim_token, encrypted_access_url, last_sync_warnings)
			VALUES ($1, 'enc-token', 'enc-url', '["Connection to Regions Bank may need attention. Auth required"]'::jsonb)
		`, wsID)
		return err
	})
	if err != nil {
		t.Fatalf("failed to seed simplefin_connections: %v", err)
	}

	push := &recordingPushService{enabled: true}
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	eval := NewEvaluator(appPool, push).WithClock(func() time.Time { return now })

	res1, err := eval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #1 failed: %v", err)
	}
	if res1.SyncWarningsSent != 1 || res1.TotalSent() != 1 || len(push.sent) != 1 {
		t.Fatalf("expected 1 sync warning sent, got res=%+v sent=%d", res1, len(push.sent))
	}
	if push.sent[0].Title != "Bank Sync Warning" || push.sent[0].URL != "/settings#bank" {
		t.Fatalf("unexpected payload: %+v", push.sent[0])
	}
	if !strings.Contains(push.sent[0].Body, "SimpleFIN Bridge") {
		t.Fatalf("expected actionable instructions in body: %q", push.sent[0].Body)
	}

	// Within 24h cooldown -> suppressed.
	res2, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now.Add(2 * time.Hour) }).EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #2 failed: %v", err)
	}
	if res2.SyncWarningsSent != 0 || res2.SuppressedByCooldown != 1 {
		t.Fatalf("expected sync warning cooldown suppression, got %+v", res2)
	}

	// Different warning still triggers immediately.
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE simplefin_connections
			SET last_sync_warnings = '["Connection to Chase may need attention. Auth required"]'::jsonb
			WHERE workspace_id = $1
		`, wsID)
		return err
	}); err != nil {
		t.Fatalf("failed to update warnings: %v", err)
	}

	res3, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now.Add(3 * time.Hour) }).EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #3 failed: %v", err)
	}
	if res3.SyncWarningsSent != 1 || len(push.sent) != 2 {
		t.Fatalf("expected new distinct warning to send, got res=%+v sent=%d", res3, len(push.sent))
	}
}

func TestBuildGroupedSpendingAlertPayload(t *testing.T) {
	dining := SpendingAlertCandidate{
		CategoryID:   uuid.New(),
		CategoryName: "Dining",
		TotalBudget:  decimal.RequireFromString("100.00"),
		TotalSpent:   decimal.RequireFromString("82.00"),
		BurnRatio:    decimal.RequireFromString("0.82"),
	}
	groceries := SpendingAlertCandidate{
		CategoryID:   uuid.New(),
		CategoryName: "Groceries",
		TotalBudget:  decimal.RequireFromString("200.00"),
		TotalSpent:   decimal.RequireFromString("220.00"),
		BurnRatio:    decimal.RequireFromString("1.10"),
	}
	coffee := SpendingAlertCandidate{
		CategoryID:   uuid.New(),
		CategoryName: "Coffee",
		TotalBudget:  decimal.RequireFromString("50.00"),
		TotalSpent:   decimal.RequireFromString("45.00"),
		BurnRatio:    decimal.RequireFromString("0.90"),
	}
	travel := SpendingAlertCandidate{
		CategoryID:   uuid.New(),
		CategoryName: "Travel",
		TotalBudget:  decimal.RequireFromString("300.00"),
		TotalSpent:   decimal.RequireFromString("255.00"),
		BurnRatio:    decimal.RequireFromString("0.85"),
	}

	// Single candidate keeps the detailed single-category format.
	single := buildGroupedSpendingAlertPayload([]SpendingAlertCandidate{dining})
	if single.Title != "Spending Alert: Dining" || single.URL != "/budget" || single.Tag != "spending-alert" {
		t.Fatalf("unexpected single payload: %+v", single)
	}
	if !strings.Contains(single.Body, "$82.00 of $100.00 (82%)") {
		t.Fatalf("unexpected single body: %q", single.Body)
	}

	// Multiple candidates (<= 3) are sorted by burn ratio descending and grouped.
	two := buildGroupedSpendingAlertPayload([]SpendingAlertCandidate{dining, groceries})
	if two.Title != "Spending Alert: 2 Categories" || two.URL != "/budget" || two.Tag != "spending-alert" {
		t.Fatalf("unexpected grouped-2 payload: %+v", two)
	}
	wantTwoBody := "Groceries (110%), Dining (82%) have reached their budget alert thresholds."
	if two.Body != wantTwoBody {
		t.Fatalf("grouped-2 body = %q, want %q", two.Body, wantTwoBody)
	}

	// More than 3 candidates lists top 3 and summarizes the rest.
	four := buildGroupedSpendingAlertPayload([]SpendingAlertCandidate{dining, groceries, coffee, travel})
	if four.Title != "Spending Alert: 4 Categories" {
		t.Fatalf("grouped-4 title = %q, want Spending Alert: 4 Categories", four.Title)
	}
	wantFourBody := "Groceries (110%), Coffee (90%), Travel (85%), and 1 more have reached their budget alert thresholds."
	if four.Body != wantFourBody {
		t.Fatalf("grouped-4 body = %q, want %q", four.Body, wantFourBody)
	}
}

func TestEvaluator_GroupedSpendingAlertsAndCooldownIntegration(t *testing.T) {
	adminPool, appPool := openTestPools(t)
	ctx := context.Background()

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Grouped Alerts WS')", wsID); err != nil {
		t.Fatalf("failed to seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to seed member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	var checkingID, catDiningID, catGroceryID, catCoffeeID, catTravelID uuid.UUID
	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Checking', 'checking', 2000.00, TRUE)
			RETURNING id
		`, wsID).Scan(&checkingID); err != nil {
			return err
		}
		for _, cat := range []struct {
			name string
			dst  *uuid.UUID
		}{
			{"Dining", &catDiningID},
			{"Groceries", &catGroceryID},
			{"Coffee", &catCoffeeID},
			{"Travel", &catTravelID},
		} {
			if err := tx.QueryRow(ctx, `
				INSERT INTO categories (workspace_id, name, group_name, monthly_budget, sort_order)
				VALUES ($1, $2, 'General', 100.00, 1)
				RETURNING id
			`, wsID, cat.name).Scan(cat.dst); err != nil {
				return err
			}
		}

		// Three categories exceed threshold simultaneously.
		for _, txn := range []struct {
			catID  uuid.UUID
			amount string
		}{
			{catDiningID, "-85.00"},
			{catGroceryID, "-110.00"},
			{catCoffeeID, "-92.00"},
		} {
			if _, err := tx.Exec(ctx, `
				INSERT INTO transactions (workspace_id, account_id, category_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
				VALUES ($1, $2, $3, 'MANUAL_OFFLINE', 'POSTED', $4, 'Merchant', '2026-05-10', TRUE)
			`, wsID, checkingID, txn.catID, txn.amount); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("failed to seed data: %v", err)
	}

	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

	// 1) Total push failure releases all 3 category cooldowns.
	failingPush := &recordingPushService{enabled: true, sendErr: errors.New("push error")}
	resFail, err := NewEvaluator(appPool, failingPush).WithClock(func() time.Time { return now }).EvaluateWorkspace(ctx, wsID, userID)
	if err == nil || resFail.SpendingAlertsSent != 0 {
		t.Fatalf("expected failure and 0 sent, got res=%+v err=%v", resFail, err)
	}

	// 2) Healthy push sends 1 grouped notification covering all 3 categories.
	push := &recordingPushService{enabled: true}
	res1, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now }).EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #1 failed: %v", err)
	}
	if res1.SpendingAlertsSent != 1 || res1.SuppressedByCooldown != 0 || len(push.sent) != 1 {
		t.Fatalf("expected 1 grouped spending alert, got res=%+v sent=%d", res1, len(push.sent))
	}
	if push.sent[0].Title != "Spending Alert: 3 Categories" || push.sent[0].Tag != "spending-alert" {
		t.Fatalf("unexpected grouped payload: %+v", push.sent[0])
	}

	// 3) 1 hour later, a 4th category goes over: first 3 are suppressed, only Travel alerts.
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, category_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, 'MANUAL_OFFLINE', 'POSTED', -88.00, 'Airline', '2026-05-10', TRUE)
		`, wsID, checkingID, catTravelID)
		return err
	}); err != nil {
		t.Fatalf("failed to insert travel txn: %v", err)
	}

	res2, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now.Add(1 * time.Hour) }).EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #2 failed: %v", err)
	}
	if res2.SpendingAlertsSent != 1 || res2.SuppressedByCooldown != 3 || len(push.sent) != 2 {
		t.Fatalf("expected 1 new alert + 3 suppressed, got res=%+v sent=%d", res2, len(push.sent))
	}
	if push.sent[1].Title != "Spending Alert: Travel" {
		t.Fatalf("expected single-category alert for Travel, got %+v", push.sent[1])
	}
}

func TestNotificationEvaluator_ReceiptOrphanedCooldown(t *testing.T) {
	adminPool, appPool := openTestPools(t)
	ctx := context.Background()

	userID := uuid.New()
	wsID := uuid.New()
	receiptID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Rcpt Push WS')", wsID); err != nil {
		t.Fatalf("failed to seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to seed member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	push := &recordingPushService{enabled: true}
	eval := NewEvaluator(appPool, push).WithClock(func() time.Time { return now })
	amt := decimal.RequireFromString("54.20")

	sent, err := eval.NotifyReceiptOrphaned(ctx, wsID, userID, receiptID, "Amazon", &amt)
	if err != nil || !sent {
		t.Fatalf("NotifyReceiptOrphaned #1 = (%v, %v), want (true, nil)", sent, err)
	}
	if len(push.sent) != 1 || push.sent[0].URL != "/receipts?highlight="+receiptID.String() {
		t.Fatalf("unexpected payload: %+v", push.sent)
	}

	// Second call within 24h cooldown is suppressed.
	sent2, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now.Add(2 * time.Hour) }).
		NotifyReceiptOrphaned(ctx, wsID, userID, receiptID, "Amazon", &amt)
	if err != nil || sent2 {
		t.Fatalf("NotifyReceiptOrphaned #2 = (%v, %v), want (false, nil)", sent2, err)
	}
	if len(push.sent) != 1 {
		t.Fatalf("expected 1 push total after cooldown suppression, got %d", len(push.sent))
	}
}

func TestBuildPendingUnmergedPayload(t *testing.T) {
	t.Run("summarizes both dropped and removed counts with merchants", func(t *testing.T) {
		p := BuildPendingUnmergedPayload(2, 1, []string{"Carters", "Shell"})
		if p.Title != "Pending Transactions Need Review" {
			t.Fatalf("title = %q", p.Title)
		}
		if p.URL != "/budget?panel=transactions&filter=dropped" {
			t.Fatalf("url = %q", p.URL)
		}
		if p.Tag != "pending-unmerged" {
			t.Fatalf("tag = %q", p.Tag)
		}
		if !strings.Contains(p.Body, "2 dropped and 1 removed pending transactions did not merge automatically") {
			t.Fatalf("body = %q", p.Body)
		}
		if !strings.Contains(p.Body, "Carters, Shell") {
			t.Fatalf("body should name the merchants: %q", p.Body)
		}
	})

	t.Run("uses singular grammar for a single dropped transaction", func(t *testing.T) {
		p := BuildPendingUnmergedPayload(1, 0, nil)
		if !strings.Contains(p.Body, "1 dropped pending transaction did not merge automatically") {
			t.Fatalf("body = %q", p.Body)
		}
		if strings.Contains(p.Body, "Review:") {
			t.Fatalf("body should omit the review list when no merchants are named: %q", p.Body)
		}
	})

	t.Run("uses singular grammar for a single removed transaction", func(t *testing.T) {
		p := BuildPendingUnmergedPayload(0, 1, nil)
		if !strings.Contains(p.Body, "1 pending transaction was automatically removed without merging") {
			t.Fatalf("body = %q", p.Body)
		}
	})

	t.Run("caps the named merchant list at three", func(t *testing.T) {
		p := BuildPendingUnmergedPayload(5, 0, []string{"A", "B", "C", "D", "E"})
		if !strings.Contains(p.Body, "A, B, C, and 2 more") {
			t.Fatalf("body = %q", p.Body)
		}
	})
}

func TestEvaluator_PendingUnmergedGroupedPushAndCooldown(t *testing.T) {
	adminPool, appPool := openTestPools(t)
	ctx := context.Background()

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Pending Alert WS')", wsID); err != nil {
		t.Fatalf("failed to seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to seed member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	seedAlert := func(kind, merchant string, amount float64) {
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO pending_unmerged_alerts (workspace_id, provider, kind, merchant_name, amount, transaction_date)
			VALUES ($1, 'SIMPLEFIN', $2, $3, $4, '2026-12-05')
		`, wsID, kind, merchant, amount); err != nil {
			t.Fatalf("failed to seed alert: %v", err)
		}
	}
	seedAlert("DROPPED", "Carters", -19.98)
	seedAlert("PRUNED", "Corner Cafe", -12.50)

	push := &recordingPushService{enabled: true}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	eval := NewEvaluator(appPool, push).WithClock(func() time.Time { return now })

	res, err := eval.EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #1 failed: %v", err)
	}
	if res.PendingUnmergedAlertsSent != 1 || res.TotalSent() != 1 || len(push.sent) != 1 {
		t.Fatalf("expected 1 grouped pending push, got res=%+v sent=%d", res, len(push.sent))
	}
	if push.sent[0].Title != "Pending Transactions Need Review" {
		t.Fatalf("unexpected title: %q", push.sent[0].Title)
	}
	if push.sent[0].URL != "/budget?panel=transactions&filter=dropped" {
		t.Fatalf("unexpected URL: %q", push.sent[0].URL)
	}
	if !strings.Contains(push.sent[0].Body, "1 dropped and 1 removed pending transactions") {
		t.Fatalf("unexpected body: %q", push.sent[0].Body)
	}

	var unnotified int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pending_unmerged_alerts WHERE workspace_id = $1 AND notified_at IS NULL
	`, wsID).Scan(&unnotified); err != nil {
		t.Fatalf("count unnotified: %v", err)
	}
	if unnotified != 0 {
		t.Fatalf("expected all alerts stamped notified_at, %d still unnotified", unnotified)
	}

	// A fresh alert inside the 24h cooldown window is suppressed, not re-sent.
	seedAlert("DROPPED", "Shell", -30.00)
	res2, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now.Add(2 * time.Hour) }).EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #2 failed: %v", err)
	}
	if res2.PendingUnmergedAlertsSent != 0 || res2.SuppressedByCooldown != 1 || len(push.sent) != 1 {
		t.Fatalf("expected cooldown suppression, got res=%+v sent=%d", res2, len(push.sent))
	}

	// Once the cooldown expires, the still-unnotified alert is sent as its own grouped push.
	res3, err := NewEvaluator(appPool, push).WithClock(func() time.Time { return now.Add(25 * time.Hour) }).EvaluateWorkspace(ctx, wsID, userID)
	if err != nil {
		t.Fatalf("EvaluateWorkspace #3 failed: %v", err)
	}
	if res3.PendingUnmergedAlertsSent != 1 || len(push.sent) != 2 {
		t.Fatalf("expected a second grouped push after cooldown, got res=%+v sent=%d", res3, len(push.sent))
	}
	if !strings.Contains(push.sent[1].Body, "1 dropped pending transaction did not merge automatically") {
		t.Fatalf("second push body = %q", push.sent[1].Body)
	}
}
