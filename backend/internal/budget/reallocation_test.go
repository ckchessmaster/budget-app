package budget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestReallocationValidation(t *testing.T) {
	svc := NewReallocationService(nil, nil, nil)
	ctx := context.Background()
	idA := uuid.New()
	idB := uuid.New()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	t.Run("rejects zero or negative amount", func(t *testing.T) {
		err := svc.TransferFunds(ctx, nil, ReallocationRequest{
			YearMonth:      nov,
			FromCategoryID: idA,
			ToCategoryID:   idB,
			Amount:         decimal.Zero,
		})
		if !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("expected ErrInvalidAmount, got %v", err)
		}

		err = svc.TransferFunds(ctx, nil, ReallocationRequest{
			YearMonth:      nov,
			FromCategoryID: idA,
			ToCategoryID:   idB,
			Amount:         decimal.NewFromFloat(-10.00),
		})
		if !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("expected ErrInvalidAmount for negative amount, got %v", err)
		}
	})

	t.Run("rejects identical source and destination categories", func(t *testing.T) {
		err := svc.TransferFunds(ctx, nil, ReallocationRequest{
			YearMonth:      nov,
			FromCategoryID: idA,
			ToCategoryID:   idA,
			Amount:         decimal.NewFromFloat(25.00),
		})
		if !errors.Is(err, ErrSameCategoryTransfer) {
			t.Fatalf("expected ErrSameCategoryTransfer, got %v", err)
		}
	})
}

func TestReallocationIntegration(t *testing.T) {
	_, appPool, wsID, userID := openTestDB(t)
	catRepo := NewCategoryRepo()
	baseRepo := NewBaselineRepo()
	reallocRepo := NewReallocationRepo()
	svc := NewReallocationService(catRepo, baseRepo, reallocRepo)
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		catA := &Category{
			WorkspaceID:   wsID,
			Name:          "Dining",
			GroupName:     "Food",
			MonthlyBudget: decimal.NewFromFloat(300.00),
			RolloverMode:  RolloverSweep,
			TargetCadence: "NONE",
		}
		catB := &Category{
			WorkspaceID:   wsID,
			Name:          "Groceries",
			GroupName:     "Food",
			MonthlyBudget: decimal.NewFromFloat(100.00),
			RolloverMode:  RolloverSweep,
			TargetCadence: "NONE",
		}
		if err := catRepo.Create(ctx, tx, catA); err != nil {
			return err
		}
		if err := catRepo.Create(ctx, tx, catB); err != nil {
			return err
		}

		if err := svc.TransferFunds(ctx, tx, ReallocationRequest{
			YearMonth:      nov,
			FromCategoryID: catA.ID,
			ToCategoryID:   catB.ID,
			Amount:         decimal.NewFromFloat(50.00),
			Reason:         "Cover groceries overspend",
		}); err != nil {
			return err
		}

		effA, err := svc.GetEffectiveTarget(ctx, tx, catA.ID, nov)
		if err != nil {
			return err
		}
		effB, err := svc.GetEffectiveTarget(ctx, tx, catB.ID, nov)
		if err != nil {
			return err
		}

		if effA.StringFixed(2) != "250.00" {
			t.Fatalf("expected catA effective target 250.00, got %s", effA.StringFixed(2))
		}
		if effB.StringFixed(2) != "150.00" {
			t.Fatalf("expected catB effective target 150.00, got %s", effB.StringFixed(2))
		}
		if effA.Add(effB).StringFixed(2) != "400.00" {
			t.Fatalf("expected total allocated 400.00, got %s", effA.Add(effB).StringFixed(2))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("TestReallocationIntegration failed: %v", err)
	}
}

func TestReallocationCapsAndBatchAtomicity(t *testing.T) {
	_, appPool, wsID, userID := openTestDB(t)
	catRepo := NewCategoryRepo()
	baseRepo := NewBaselineRepo()
	reallocRepo := NewReallocationRepo()
	incomeRepo := NewPlannedIncomeRepo()
	svc := NewReallocationService(catRepo, baseRepo, reallocRepo)
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		if err := incomeRepo.Create(ctx, tx, &MonthlyPlannedIncome{
			WorkspaceID: wsID,
			YearMonth:   nov,
			Name:        "Paycheck",
			Amount:      decimal.NewFromFloat(500.00),
		}); err != nil {
			return err
		}

		gas := &Category{
			WorkspaceID:   wsID,
			Name:          "Gas/Tolls",
			GroupName:     "Transport",
			MonthlyBudget: decimal.NewFromFloat(200.00),
			RolloverMode:  RolloverSweep,
			TargetCadence: "NONE",
		}
		dining := &Category{
			WorkspaceID:   wsID,
			Name:          "Dining",
			GroupName:     "Food",
			MonthlyBudget: decimal.NewFromFloat(150.00),
			RolloverMode:  RolloverSweep,
			TargetCadence: "NONE",
		}
		groceries := &Category{
			WorkspaceID:   wsID,
			Name:          "Groceries",
			GroupName:     "Food",
			MonthlyBudget: decimal.NewFromFloat(100.00),
			RolloverMode:  RolloverSweep,
			TargetCadence: "NONE",
		}
		for _, c := range []*Category{gas, dining, groceries} {
			if err := catRepo.Create(ctx, tx, c); err != nil {
				return err
			}
		}
		if err := baseRepo.InitializeMonth(ctx, tx, nov); err != nil {
			return err
		}

		acctID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Checking', 'checking', 1000.00, TRUE)
		`, acctID, wsID); err != nil {
			return err
		}
		// Gas spent $110.29 -> $89.71 available. Groceries spent $574.46 -> -$474.46 deficit.
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, category_id, amount, merchant_raw, transaction_date, status)
			VALUES
				($1, $2, $3, -110.29, 'Racetrac', '2026-11-10', 'POSTED'),
				($1, $2, $4, -574.46, 'Publix', '2026-11-12', 'POSTED')
		`, wsID, acctID, gas.ID, groceries.ID); err != nil {
			return err
		}

		// 1. Pulling $474.46 from Gas/Tolls ($89.71 available) must fail.
		err := svc.TransferFunds(ctx, tx, ReallocationRequest{
			YearMonth:      nov,
			FromCategoryID: gas.ID,
			ToCategoryID:   groceries.ID,
			Amount:         decimal.NewFromFloat(474.46),
			Reason:         "Over-pull attempt",
		})
		if !errors.Is(err, ErrInsufficientDonorFunds) {
			t.Fatalf("expected ErrInsufficientDonorFunds, got %v", err)
		}

		// 2. Multi-leg batch where leg 2 exceeds LTB ($50 available) must fail atomically (leg 1 rolled back).
		_, _, err = svc.TransferBatch(ctx, tx, ReallocationBatchRequest{
			YearMonth:    nov,
			ToCategoryID: groceries.ID,
			Reason:       "Atomic batch failure",
			Legs: []ReallocationLeg{
				{SourceType: ReallocSourceCategory, FromCategoryID: &gas.ID, Amount: decimal.NewFromFloat(89.71)},
				{SourceType: ReallocSourceLeftToBudget, Amount: decimal.NewFromFloat(60.00)},
			},
		})
		if !errors.Is(err, ErrInsufficientLeftToBudget) {
			t.Fatalf("expected ErrInsufficientLeftToBudget, got %v", err)
		}
		listAfterFail, err := reallocRepo.ListByMonth(ctx, tx, nov)
		if err != nil {
			return err
		}
		if len(listAfterFail) != 0 {
			t.Fatalf("expected 0 rows after failed batch, got %d", len(listAfterFail))
		}

		// 3. Valid 4-source split: Gas ($89.71) + Dining ($150) + LTB ($50) + Savings Draw ($184.75) = $474.46.
		batchID, created, err := svc.TransferBatch(ctx, tx, ReallocationBatchRequest{
			YearMonth:    nov,
			ToCategoryID: groceries.ID,
			Reason:       "Split cover",
			Legs: []ReallocationLeg{
				{SourceType: ReallocSourceCategory, FromCategoryID: &gas.ID, Amount: decimal.NewFromFloat(89.71)},
				{SourceType: ReallocSourceCategory, FromCategoryID: &dining.ID, Amount: decimal.NewFromFloat(150.00)},
				{SourceType: ReallocSourceLeftToBudget, Amount: decimal.NewFromFloat(50.00)},
				{SourceType: ReallocSourceSavingsDraw, Amount: decimal.NewFromFloat(184.75)},
			},
		})
		if err != nil {
			t.Fatalf("expected valid 4-source batch to succeed, got %v", err)
		}
		if batchID == uuid.Nil || len(created) != 4 {
			t.Fatalf("unexpected batch result: batchID=%v len=%d", batchID, len(created))
		}

		details, err := ComputeMonthDetails(ctx, tx, nov)
		if err != nil {
			return err
		}
		if details.Summary.IsUnbalanced {
			t.Fatalf("expected IsUnbalanced = false after full split cover")
		}
		if details.Summary.TotalSavingsDraws.StringFixed(2) != "184.75" {
			t.Fatalf("TotalSavingsDraws = %s, want 184.75", details.Summary.TotalSavingsDraws.StringFixed(2))
		}
		if details.Summary.ReadyToAssign.StringFixed(2) != "0.00" {
			t.Fatalf("ReadyToAssign = %s, want 0.00", details.Summary.ReadyToAssign.StringFixed(2))
		}

		// Verify Gas remaining is $0.00 and originalPlanned is untouched.
		for _, c := range details.Categories {
			if c.ID == gas.ID {
				if c.OriginalPlanned.StringFixed(2) != "200.00" {
					t.Fatalf("Gas OriginalPlanned = %s, want 200.00", c.OriginalPlanned.StringFixed(2))
				}
				if c.NetTransfer.StringFixed(2) != "-89.71" {
					t.Fatalf("Gas NetTransfer = %s, want -89.71", c.NetTransfer.StringFixed(2))
				}
				if c.Remaining.StringFixed(2) != "0.00" {
					t.Fatalf("Gas Remaining = %s, want 0.00", c.Remaining.StringFixed(2))
				}
			}
			if c.ID == groceries.ID && c.Remaining.StringFixed(2) != "0.00" {
				t.Fatalf("Groceries Remaining = %s, want 0.00", c.Remaining.StringFixed(2))
			}
		}

		// 4. Undo single leg (Savings Draw) -> Groceries returns to -$184.75 and TotalSavingsDraws -> 0.
		var savingsLegID uuid.UUID
		for _, r := range created {
			if r.SourceType == ReallocSourceSavingsDraw {
				savingsLegID = r.ID
			}
		}
		if err := svc.UndoReallocation(ctx, tx, savingsLegID); err != nil {
			t.Fatalf("UndoReallocation failed: %v", err)
		}
		detailsAfterSingleUndo, err := ComputeMonthDetails(ctx, tx, nov)
		if err != nil {
			return err
		}
		if detailsAfterSingleUndo.Summary.TotalSavingsDraws.StringFixed(2) != "0.00" {
			t.Fatalf("TotalSavingsDraws after undo = %s, want 0.00", detailsAfterSingleUndo.Summary.TotalSavingsDraws.StringFixed(2))
		}

		// 5. Undo whole remaining batch.
		if err := svc.UndoReallocationBatch(ctx, tx, batchID); err != nil {
			t.Fatalf("UndoReallocationBatch failed: %v", err)
		}
		finalList, err := reallocRepo.ListByMonth(ctx, tx, nov)
		if err != nil {
			return err
		}
		if len(finalList) != 0 {
			t.Fatalf("expected 0 reallocations after batch undo, got %d", len(finalList))
		}

		// 6. Savings draw cap enforcement against UnreservedCash.
		err = svc.TransferFunds(ctx, tx, ReallocationRequest{
			YearMonth:    nov,
			SourceType:   ReallocSourceSavingsDraw,
			ToCategoryID: groceries.ID,
			Amount:       decimal.NewFromFloat(1500.00),
		})
		if !errors.Is(err, ErrInsufficientUnreservedCash) {
			t.Fatalf("expected ErrInsufficientUnreservedCash, got %v", err)
		}

		// 7. Rollover sweep rows cannot be undone via UndoReallocation.
		var sweepID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO budget_reallocations (workspace_id, year_month, source_type, from_category_id, to_category_id, amount, reason, is_rollover_sweep)
			VALUES ($1, $2::date, 'CATEGORY', $3, $4, 10.00, 'Sweep', TRUE)
			RETURNING id
		`, wsID, nov, gas.ID, dining.ID).Scan(&sweepID); err != nil {
			return err
		}
		if err := svc.UndoReallocation(ctx, tx, sweepID); !errors.Is(err, ErrRolloverSweepImmutable) {
			t.Fatalf("expected ErrRolloverSweepImmutable, got %v", err)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("TestReallocationCapsAndBatchAtomicity failed: %v", err)
	}
}

func TestReallocationHTTP_UndoDeferralAndDeleteCleanup(t *testing.T) {
	_, appPool, wsID, userID := openTestDB(t)
	ctx := context.Background()

	router := chi.NewRouter()
	RegisterRoutes(router, appPool)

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

	var donorID, targetID uuid.UUID
	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		catRepo := NewCategoryRepo()
		baseRepo := NewBaselineRepo()
		donor := &Category{WorkspaceID: wsID, Name: "Dining", GroupName: "Food", MonthlyBudget: decimal.NewFromInt(100), RolloverMode: RolloverSweep, TargetCadence: "NONE"}
		target := &Category{WorkspaceID: wsID, Name: "Groceries", GroupName: "Food", MonthlyBudget: decimal.NewFromInt(100), RolloverMode: RolloverSweep, TargetCadence: "NONE"}
		if err := catRepo.Create(ctx, tx, donor); err != nil {
			return err
		}
		if err := catRepo.Create(ctx, tx, target); err != nil {
			return err
		}
		nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		if err := baseRepo.InitializeMonth(ctx, tx, nov); err != nil {
			return err
		}
		acctID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Checking', 'checking', 1000.00, TRUE)
		`, acctID, wsID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, category_id, amount, merchant_raw, transaction_date, status)
			VALUES ($1, $2, $3, -250.00, 'Market', '2026-11-15', 'POSTED')
		`, wsID, acctID, target.ID); err != nil {
			return err
		}
		donorID = donor.ID
		targetID = target.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed failed: %v", err)
	}

	// 1. Defer deficit at workspace level.
	rec := doReq(http.MethodPut, "/api/v1/budget/deficit-deferral", map[string]any{
		"year_month": "2026-11",
		"deferred":   true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT deficit-deferral status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Partial cover from Dining ($100) via batch endpoint.
	rec = doReq(http.MethodPost, "/api/v1/budget/reallocate", map[string]any{
		"year_month":     "2026-11",
		"to_category_id": targetID,
		"reason":         "Partial cover",
		"transfers": []map[string]any{
			{"source_type": "CATEGORY", "from_category_id": donorID, "amount": 100.0},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST reallocate status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Delete Dining from 2026-11 -> cleans up its reallocation so Groceries net_transfer becomes 0.
	rec = doReq(http.MethodDelete, "/api/v1/categories/"+donorID.String()+"?month=2026-11", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE category status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = doReq(http.MethodGet, "/api/v1/budget?month=2026-11", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET budget status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload MonthBudgetDetails
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode budget payload: %v", err)
	}
	if len(payload.Reallocations) != 0 {
		t.Fatalf("expected 0 reallocations after deleting donor category, got %d", len(payload.Reallocations))
	}
	if payload.DeficitDeferredAt == nil || payload.DeficitDeferredAmount == nil || payload.DeficitDeferredAmount.StringFixed(2) != "150.00" {
		t.Fatalf("expected persisted deficit deferral of 150.00, got at=%v amt=%v", payload.DeficitDeferredAt, payload.DeficitDeferredAmount)
	}
	for _, c := range payload.Categories {
		if c.ID == targetID && !c.NetTransfer.IsZero() {
			t.Fatalf("expected Groceries NetTransfer 0.00 after donor deletion, got %s", c.NetTransfer.StringFixed(2))
		}
	}

	// 4. Cover full remaining deficit ($150) via SAVINGS_DRAW -> auto-clears deficit deferral.
	rec = doReq(http.MethodPost, "/api/v1/budget/reallocate", map[string]any{
		"year_month":     "2026-11",
		"to_category_id": targetID,
		"reason":         "Cover from cushion",
		"transfers": []map[string]any{
			{"source_type": "SAVINGS_DRAW", "amount": 150.0},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST savings draw status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = doReq(http.MethodGet, "/api/v1/budget?month=2026-11", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET budget after full cover status=%d", rec.Code)
	}
	var payload2 MonthBudgetDetails
	if err := json.Unmarshal(rec.Body.Bytes(), &payload2); err != nil {
		t.Fatalf("decode budget payload2: %v", err)
	}
	if payload2.DeficitDeferredAt != nil {
		t.Fatalf("expected deficit deferral to auto-clear when all deficits resolved")
	}
	if payload2.DeficitPreview != nil {
		t.Fatalf("expected DeficitPreview to be nil when balanced, got %+v", payload2.DeficitPreview)
	}
}
