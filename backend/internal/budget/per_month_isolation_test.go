package budget_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/budget"
	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/transaction"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func openIsolationTestDB(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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
		t.Skipf("skipping DB test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping DB test: %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping DB test: %v", err)
	}

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Isolation Test WS')", wsID); err != nil {
		adminPool.Close()
		appPool.Close()
		t.Fatalf("create test workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		adminPool.Close()
		appPool.Close()
		t.Fatalf("create test member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool, wsID, userID
}

func TestPerMonthBudgetIsolationAndLocks_HTTP(t *testing.T) {
	adminPool, appPool, wsID, userID := openIsolationTestDB(t)
	ctx := context.Background()

	router := chi.NewRouter()
	budget.RegisterRoutes(router, appPool)
	categorization.RegisterRoutes(router, appPool)
	transaction.RegisterRoutes(router, appPool, nil)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		ctxWithUser := context.WithValue(req.Context(), middleware.UserIDKey, userID)
		ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
			WorkspaceID: wsID,
			UserID:      userID,
			Role:        middleware.RoleOwner,
		})
		req = req.WithContext(db.WithWorkspaceID(ctxWithWS, wsID))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	now := time.Now().UTC()
	curYM := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	prevYM := curYM.AddDate(0, -1, 0)
	nextYM := curYM.AddDate(0, 1, 0)
	pastEmptyYM := curYM.AddDate(0, -2, 0)

	curStr := curYM.Format("2006-01")
	prevStr := prevYM.Format("2006-01")
	nextStr := nextYM.Format("2006-01")
	pastEmptyStr := pastEmptyYM.Format("2006-01")

	var acctID, baseCatID uuid.UUID
	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		acctID = uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Checking', 'checking', 3000.00, TRUE)
		`, acctID, wsID); err != nil {
			return err
		}

		if err := budget.NewBaselineRepo().EnsureMonthMetadata(ctx, tx, prevYM); err != nil {
			return err
		}
		baseCat := &budget.Category{
			WorkspaceID:   wsID,
			Name:          "Groceries",
			GroupName:     "Essentials",
			MonthlyBudget: decimal.NewFromInt(500),
			RolloverMode:  budget.RolloverSweep,
			TargetCadence: "NONE",
			SortOrder:     0,
		}
		if err := budget.NewCategoryRepo().Create(ctx, tx, baseCat); err != nil {
			return err
		}
		baseCatID = baseCat.ID
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_category_budgets (
				workspace_id, category_id, year_month, original_planned, carryover_balance,
				name, group_name, rollover_mode, target_cadence, sort_order,
				budget_alert_enabled, budget_alert_threshold_pct
			) VALUES ($1, $2, $3::date, 500.00, 0.00, 'Groceries', 'Essentials', 'SWEEP', 'NONE', 0, TRUE, 80)
		`, wsID, baseCatID, prevYM); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed fixture: %v", err)
	}

	for _, uninitMonth := range []string{curStr, nextStr, pastEmptyStr} {
		rec := doReq(http.MethodGet, "/api/v1/budget?month="+uninitMonth, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET uninitialized month %s = %d: %s", uninitMonth, rec.Code, rec.Body.String())
		}
		var d budget.MonthBudgetDetails
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatalf("decode uninitialized month %s: %v", uninitMonth, err)
		}
		if d.IsInitialized || len(d.Categories) != 0 {
			t.Fatalf("expected uninitialized month %s to stay empty on GET, got init=%v cats=%d", uninitMonth, d.IsInitialized, len(d.Categories))
		}
	}

	if recCats := doReq(http.MethodGet, "/api/v1/categories?month="+nextStr, nil); recCats.Code != http.StatusOK {
		t.Fatalf("GET categories for uninitialized future month = %d: %s", recCats.Code, recCats.Body.String())
	} else {
		var cats []budget.Category
		if err := json.Unmarshal(recCats.Body.Bytes(), &cats); err != nil {
			t.Fatalf("decode uninitialized categories: %v", err)
		}
		if len(cats) != 0 {
			t.Fatalf("expected GET /api/v1/categories on uninitialized future month to return 0 categories, got %d", len(cats))
		}
	}

	// Creating a category in an uninitialized future month must NOT clone prior-month categories.
	futureOnlyStr := curYM.AddDate(0, 2, 0).Format("2006-01")
	recFutureOnly := doReq(http.MethodPost, "/api/v1/categories", map[string]any{
		"name":           "Future Solo",
		"group_name":     "Future",
		"monthly_budget": 100,
		"rollover_mode":  "SWEEP",
		"target_cadence": "NONE",
		"sort_order":     0,
		"year_month":     futureOnlyStr,
	})
	if recFutureOnly.Code != http.StatusCreated {
		t.Fatalf("create future-only category = %d: %s", recFutureOnly.Code, recFutureOnly.Body.String())
	}
	recFutureOnlyBudget := doReq(http.MethodGet, "/api/v1/budget?month="+futureOnlyStr, nil)
	var futureOnlyDetails budget.MonthBudgetDetails
	_ = json.Unmarshal(recFutureOnlyBudget.Body.Bytes(), &futureOnlyDetails)
	if !futureOnlyDetails.IsInitialized || len(futureOnlyDetails.Categories) != 1 || futureOnlyDetails.Categories[0].Name != "Future Solo" {
		t.Fatalf("expected future-only month to have only Future Solo, got init=%v cats=%+v", futureOnlyDetails.IsInitialized, futureOnlyDetails.Categories)
	}

	// Explicitly copy prevStr -> curStr and curStr -> nextStr for isolation assertions below.
	for _, pair := range [][2]string{{prevStr, curStr}, {curStr, nextStr}} {
		rec := doReq(http.MethodPost, "/api/v1/budget/copy-month", map[string]string{
			"source_month": pair[0],
			"target_month": pair[1],
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("copy-month %s -> %s = %d: %s", pair[0], pair[1], rec.Code, rec.Body.String())
		}
	}

	recCreateFuture := doReq(http.MethodPost, "/api/v1/categories", map[string]any{
		"name":           "Holiday Gifts",
		"group_name":     "Seasonal",
		"monthly_budget": 250,
		"rollover_mode":  "SWEEP",
		"target_cadence": "NONE",
		"sort_order":     1,
		"year_month":     nextStr,
	})
	if recCreateFuture.Code != http.StatusCreated {
		t.Fatalf("create future category = %d: %s", recCreateFuture.Code, recCreateFuture.Body.String())
	}

	for _, checkMonth := range []string{prevStr, curStr} {
		rec := doReq(http.MethodGet, "/api/v1/budget?month="+checkMonth, nil)
		var d budget.MonthBudgetDetails
		_ = json.Unmarshal(rec.Body.Bytes(), &d)
		if len(d.Categories) != 1 || d.Categories[0].Name != "Groceries" {
			t.Fatalf("month %s unexpectedly modified after future create: %+v", checkMonth, d.Categories)
		}
	}

	recEditFuture := doReq(http.MethodPut, "/api/v1/categories/"+baseCatID.String(), map[string]any{
		"name":           "Organic Food",
		"group_name":     "Food",
		"monthly_budget": 775,
		"rollover_mode":  "SWEEP",
		"target_cadence": "NONE",
		"sort_order":     0,
		"year_month":     nextStr,
	})
	if recEditFuture.Code != http.StatusOK {
		t.Fatalf("update future category = %d: %s", recEditFuture.Code, recEditFuture.Body.String())
	}
	recCurAfter := doReq(http.MethodGet, "/api/v1/budget?month="+curStr, nil)
	var curAfter budget.MonthBudgetDetails
	_ = json.Unmarshal(recCurAfter.Body.Bytes(), &curAfter)
	if curAfter.Categories[0].Name != "Groceries" || !curAfter.Categories[0].OriginalPlanned.Equal(decimal.NewFromInt(500)) {
		t.Fatalf("cur month leaked edit from future month: %+v", curAfter.Categories[0])
	}

	recRule := doReq(http.MethodPost, "/api/v1/categorization/rules", map[string]any{
		"match_type":       "CONTAINS",
		"merchant_pattern": "TRADER JOES",
		"direction":        "EXPENSE",
		"category_id":      baseCatID.String(),
		"apply_now":        false,
	})
	if recRule.Code != http.StatusCreated {
		t.Fatalf("create rule = %d: %s", recRule.Code, recRule.Body.String())
	}

	recRenameCur := doReq(http.MethodPut, "/api/v1/categories/"+baseCatID.String(), map[string]any{
		"name":           "Food & Market",
		"group_name":     "Essentials",
		"monthly_budget": 500,
		"rollover_mode":  "SWEEP",
		"target_cadence": "NONE",
		"sort_order":     0,
		"year_month":     curStr,
	})
	if recRenameCur.Code != http.StatusOK {
		t.Fatalf("rename cur category = %d: %s", recRenameCur.Code, recRenameCur.Body.String())
	}
	recRules := doReq(http.MethodGet, "/api/v1/categorization/rules", nil)
	var rulesResp struct {
		Rules []categorization.Rule `json:"rules"`
	}
	_ = json.Unmarshal(recRules.Body.Bytes(), &rulesResp)
	if len(rulesResp.Rules) != 1 || rulesResp.Rules[0].TargetCategoryName == nil || *rulesResp.Rules[0].TargetCategoryName != "Food & Market" || rulesResp.Rules[0].IsOrphaned {
		t.Fatalf("expected live renamed target 'Food & Market' and not orphaned, got %+v", rulesResp.Rules)
	}

	var prevTxID, curTxID, prevUncatTxID uuid.UUID
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		txSvc := transaction.NewService(transaction.NewRepo(), account.NewRepo())
		t1, err := txSvc.CreateTransaction(ctx, tx, transaction.CreateSplitTransactionRequest{
			AccountID:       acctID,
			TotalAmount:     decimal.NewFromFloat(-40.00),
			MerchantRaw:     "TRADER JOES PREV",
			CategoryID:      &baseCatID,
			TransactionDate: prevYM.AddDate(0, 0, 5),
		})
		if err != nil {
			return err
		}
		prevTxID = t1.ID

		t2, err := txSvc.CreateTransaction(ctx, tx, transaction.CreateSplitTransactionRequest{
			AccountID:       acctID,
			TotalAmount:     decimal.NewFromFloat(-55.00),
			MerchantRaw:     "TRADER JOES CUR",
			CategoryID:      &baseCatID,
			TransactionDate: curYM.AddDate(0, 0, 5),
		})
		if err != nil {
			return err
		}
		curTxID = t2.ID

		t3, err := txSvc.CreateTransaction(ctx, tx, transaction.CreateSplitTransactionRequest{
			AccountID:       acctID,
			TotalAmount:     decimal.NewFromFloat(-15.00),
			MerchantRaw:     "LATE COFFEE",
			TransactionDate: prevYM.AddDate(0, 0, 27),
		})
		if err != nil {
			return err
		}
		prevUncatTxID = t3.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed transactions: %v", err)
	}

	recDelCur := doReq(http.MethodDelete, "/api/v1/categories/"+baseCatID.String()+"?month="+curStr, nil)
	if recDelCur.Code != http.StatusNoContent {
		t.Fatalf("delete cur category = %d: %s", recDelCur.Code, recDelCur.Body.String())
	}

	var curCatAfter, prevCatAfter *uuid.UUID
	_ = adminPool.QueryRow(ctx, `SELECT category_id FROM transactions WHERE id = $1`, curTxID).Scan(&curCatAfter)
	_ = adminPool.QueryRow(ctx, `SELECT category_id FROM transactions WHERE id = $1`, prevTxID).Scan(&prevCatAfter)
	if curCatAfter != nil {
		t.Fatalf("expected curTxID to be uncategorized after deleting from curStr, got %v", curCatAfter)
	}
	if prevCatAfter == nil || *prevCatAfter != baseCatID {
		t.Fatalf("expected prevTxID to stay categorized, got %v", prevCatAfter)
	}

	recRulesAfterDel := doReq(http.MethodGet, "/api/v1/categorization/rules", nil)
	_ = json.Unmarshal(recRulesAfterDel.Body.Bytes(), &rulesResp)
	if len(rulesResp.Rules) != 1 || !rulesResp.Rules[0].IsOrphaned {
		t.Fatalf("expected rule to remain and be marked orphaned, got %+v", rulesResp.Rules)
	}
	recStatus := doReq(http.MethodGet, "/api/v1/categorization/rules/status", nil)
	var statusResp struct {
		OrphanedCount int `json:"orphaned_count"`
	}
	_ = json.Unmarshal(recStatus.Body.Bytes(), &statusResp)
	if statusResp.OrphanedCount != 1 {
		t.Fatalf("orphaned_count = %d, want 1", statusResp.OrphanedCount)
	}

	recCopy := doReq(http.MethodPost, "/api/v1/budget/copy-month", map[string]string{
		"source_month": prevStr,
		"target_month": pastEmptyStr,
	})
	if recCopy.Code != http.StatusOK {
		t.Fatalf("copy month = %d: %s", recCopy.Code, recCopy.Body.String())
	}
	recPastCopied := doReq(http.MethodGet, "/api/v1/budget?month="+pastEmptyStr, nil)
	var pastCopied budget.MonthBudgetDetails
	_ = json.Unmarshal(recPastCopied.Body.Bytes(), &pastCopied)
	if !pastCopied.IsInitialized || len(pastCopied.Categories) != 1 {
		t.Fatalf("expected copied past month to have 1 category, got init=%v cats=%d", pastCopied.IsInitialized, len(pastCopied.Categories))
	}

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO month_end_rollover_runs (workspace_id, source_month, target_month)
		VALUES ($1, $2::date, $3::date)
	`, wsID, prevYM, curYM); err != nil {
		t.Fatalf("insert rollover run: %v", err)
	}

	if rec := doReq(http.MethodPut, "/api/v1/budget/categories/"+baseCatID.String(), map[string]any{
		"year_month":       prevStr,
		"original_planned": 999,
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 editing closed month planned budget, got %d", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/v1/transactions/"+prevTxID.String(), map[string]any{
		"merchant_clean": "Edited Locked",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 editing closed month tx, got %d", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/v1/transactions/"+prevTxID.String(), map[string]any{
		"review_ignored": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 ignoring review on closed month tx, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPatch, "/api/v1/transactions/"+prevTxID.String(), map[string]any{
		"review_ignored": true,
		"merchant_clean": "Edited Locked",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 editing closed month tx when combined with review_ignored, got %d", rec.Code)
	}
	if rec := doReq(http.MethodPatch, "/api/v1/transactions/"+prevUncatTxID.String(), map[string]any{
		"budget_month":   curStr,
		"merchant_clean": "Moved Late Merchant",
		"user_notes":     "counted in current month",
	}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 moving uncategorized tx out of closed month, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := adminPool.Exec(ctx, `UPDATE transactions SET needs_review = TRUE WHERE id = $1`, prevTxID); err != nil {
		t.Fatalf("mark prevTx needs_review: %v", err)
	}
	if rec := doReq(http.MethodPatch, "/api/v1/transactions/"+prevTxID.String(), map[string]any{
		"budget_month": curStr,
	}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 moving needs_review tx out of closed month, got %d: %s", rec.Code, rec.Body.String())
	}

	if rec := doReq(http.MethodPost, "/api/v1/budget/reopen-month", map[string]string{"year_month": prevStr}); rec.Code != http.StatusOK {
		t.Fatalf("reopen month = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/api/v1/budget/categories/"+baseCatID.String(), map[string]any{
		"year_month":       prevStr,
		"original_planned": 525,
	}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 editing reopened month, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestEmptyGroupPreservationOnDeleteAndMove_HTTP(t *testing.T) {
	_, appPool, wsID, userID := openIsolationTestDB(t)

	router := chi.NewRouter()
	budget.RegisterRoutes(router, appPool)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		ctxWithUser := context.WithValue(req.Context(), middleware.UserIDKey, userID)
		ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
			WorkspaceID: wsID,
			UserID:      userID,
			Role:        middleware.RoleOwner,
		})
		req = req.WithContext(db.WithWorkspaceID(ctxWithWS, wsID))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	curStr := time.Now().UTC().Format("2006-01")

	createCat := func(name, groupName string, sortOrder int) string {
		rec := doReq(http.MethodPost, "/api/v1/categories", map[string]any{
			"name":           name,
			"group_name":     groupName,
			"monthly_budget": 100,
			"rollover_mode":  "SWEEP",
			"sort_order":     sortOrder,
			"year_month":     curStr,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create category %s = %d: %s", name, rec.Code, rec.Body.String())
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode created category: %v", err)
		}
		return out.ID
	}

	getGroupMeta := func() budget.MonthGroupMetadata {
		rec := doReq(http.MethodGet, "/api/v1/budget?month="+curStr, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get budget = %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			GroupMetadata budget.MonthGroupMetadata `json:"group_metadata"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode budget summary: %v", err)
		}
		return out.GroupMetadata
	}

	contains := func(list []string, target string) bool {
		for _, item := range list {
			if item == target {
				return true
			}
		}
		return false
	}

	catA1 := createCat("Rent", "Housing", 0)
	catA2 := createCat("Insurance", "Housing", 1)
	catB1 := createCat("Netflix", "Subscriptions", 2)

	// Deleting one of two items in Housing must NOT mark Housing as empty.
	if rec := doReq(http.MethodDelete, "/api/v1/categories/"+catA1+"?month="+curStr, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete catA1 = %d: %s", rec.Code, rec.Body.String())
	}
	meta := getGroupMeta()
	if contains(meta.EmptyGroups, "Housing") {
		t.Fatalf("expected Housing not to be in empty_groups while catA2 remains, got %v", meta.EmptyGroups)
	}

	// Deleting the last item in Housing must preserve Housing in empty_groups and snapshot group_order.
	if rec := doReq(http.MethodDelete, "/api/v1/categories/"+catA2+"?month="+curStr, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete catA2 = %d: %s", rec.Code, rec.Body.String())
	}
	meta = getGroupMeta()
	if !contains(meta.EmptyGroups, "Housing") {
		t.Fatalf("expected Housing in empty_groups after deleting last item, got %v", meta.EmptyGroups)
	}
	if len(meta.GroupOrder) != 2 || meta.GroupOrder[0] != "Housing" || meta.GroupOrder[1] != "Subscriptions" {
		t.Fatalf("expected pre-delete group_order [Housing Subscriptions], got %v", meta.GroupOrder)
	}

	// Moving the last item in Subscriptions into empty Housing must preserve Subscriptions in empty_groups
	// and remove Housing from empty_groups.
	if rec := doReq(http.MethodPut, "/api/v1/categories/"+catB1, map[string]any{
		"name":           "Netflix",
		"group_name":     "Housing",
		"monthly_budget": 100,
		"rollover_mode":  "SWEEP",
		"sort_order":     0,
		"year_month":     curStr,
	}); rec.Code != http.StatusOK {
		t.Fatalf("move catB1 = %d: %s", rec.Code, rec.Body.String())
	}
	meta = getGroupMeta()
	if contains(meta.EmptyGroups, "Housing") {
		t.Fatalf("expected Housing removed from empty_groups after moving item into it, got %v", meta.EmptyGroups)
	}
	if !contains(meta.EmptyGroups, "Subscriptions") {
		t.Fatalf("expected Subscriptions in empty_groups after moving last item out, got %v", meta.EmptyGroups)
	}
}
