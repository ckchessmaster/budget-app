package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// SpendRecommendation captures a trailing 3-month spend trend comparison against a category's planned budget.
type SpendRecommendation struct {
	CategoryID          uuid.UUID       `json:"category_id"`
	CategoryName        string          `json:"category_name"`
	CurrentPlanned      decimal.Decimal `json:"current_planned"`
	TrailingMedianSpend decimal.Decimal `json:"trailing_median_spend"`
	PercentageDeviation decimal.Decimal `json:"percentage_deviation"`
	ShouldPrompt        bool            `json:"should_prompt"`
}

var recommendationDeviationThreshold = decimal.RequireFromString("0.15")

func medianOfThree(a, b, c decimal.Decimal) decimal.Decimal {
	vals := []decimal.Decimal{roundMoney(a), roundMoney(b), roundMoney(c)}
	sort.Slice(vals, func(i, j int) bool {
		return vals[i].Cmp(vals[j]) < 0
	})
	return roundMoney(vals[1])
}

// EvaluateCategorySpendRecommendation compares trailing 3-month median spend against currentPlanned.
func EvaluateCategorySpendRecommendation(
	categoryID uuid.UUID,
	categoryName string,
	currentPlanned, m1Spend, m2Spend, m3Spend decimal.Decimal,
) SpendRecommendation {
	planned := roundMoney(currentPlanned)
	median := roundMoney(medianOfThree(m1Spend, m2Spend, m3Spend))
	pctDeviation := decimal.Zero
	shouldPrompt := false

	if planned.GreaterThan(decimal.Zero) {
		rawDeviation := median.Sub(planned).Abs().Div(planned)
		pctDeviation = rawDeviation.Round(4)
		// Require positive trailing median spend so brand-new categories or dormant sinking funds don't prompt $0.
		if median.GreaterThan(decimal.Zero) && rawDeviation.GreaterThan(recommendationDeviationThreshold) {
			shouldPrompt = true
		}
	}

	return SpendRecommendation{
		CategoryID:          categoryID,
		CategoryName:        categoryName,
		CurrentPlanned:      planned,
		TrailingMedianSpend: median,
		PercentageDeviation: pctDeviation,
		ShouldPrompt:        shouldPrompt,
	}
}

// ComputeSpendRecommendations evaluates trailing 3-month median spend trends for every category in workspaceID for yearMonth.
func ComputeSpendRecommendations(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	yearMonth time.Time,
) ([]SpendRecommendation, error) {
	if workspaceID == uuid.Nil {
		var err error
		workspaceID, err = db.ActiveWorkspaceID(ctx, tx)
		if err != nil {
			return nil, err
		}
	}

	ym := NormalizeYearMonth(yearMonth)
	m1 := ym.AddDate(0, -1, 0)
	m2 := ym.AddDate(0, -2, 0)
	m3 := ym.AddDate(0, -3, 0)

	type categoryPlannedRow struct {
		id        uuid.UUID
		name      string
		planned   decimal.Decimal
		dismissed bool
	}

	catRows, err := tx.Query(ctx, `
		SELECT c.id,
		       COALESCE(NULLIF(mcb.name, ''), c.name) AS name,
		       mcb.original_planned AS current_planned,
		       mcb.recommendation_dismissed_at IS NOT NULL AS dismissed
		FROM monthly_category_budgets mcb
		INNER JOIN categories c
		        ON c.id = mcb.category_id
		       AND c.workspace_id = mcb.workspace_id
		WHERE mcb.workspace_id = $1
		  AND mcb.year_month = $2::date
		ORDER BY COALESCE(mcb.sort_order, c.sort_order) ASC,
		         COALESCE(NULLIF(mcb.group_name, ''), c.group_name) ASC,
		         COALESCE(NULLIF(mcb.name, ''), c.name) ASC
	`, workspaceID, ym)
	if err != nil {
		return nil, fmt.Errorf("failed to load category planned budgets for recommendations: %w", err)
	}
	defer catRows.Close()

	cats := make([]categoryPlannedRow, 0)
	for catRows.Next() {
		var row categoryPlannedRow
		if err := catRows.Scan(&row.id, &row.name, &row.planned, &row.dismissed); err != nil {
			return nil, fmt.Errorf("failed to scan category planned budget: %w", err)
		}
		cats = append(cats, row)
	}
	if err := catRows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating category planned budgets: %w", err)
	}

	spendRows, err := tx.Query(ctx, `
		SELECT t.category_id,
		       COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) AS spend_month,
		       GREATEST(0, COALESCE(SUM(-t.amount), 0)) AS total_spent
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id
		WHERE t.workspace_id = $1
		  AND a.workspace_id = $1
		  AND t.category_id IS NOT NULL
		  AND t.is_transfer = FALSE
		  AND a.is_on_budget = TRUE
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $2::date
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $3::date
		GROUP BY t.category_id, COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date)
	`, workspaceID, m3, ym)
	if err != nil {
		return nil, fmt.Errorf("failed to load trailing monthly spend for recommendations: %w", err)
	}
	defer spendRows.Close()

	monthlySpendByCat := make(map[uuid.UUID][3]decimal.Decimal)
	for spendRows.Next() {
		var catID uuid.UUID
		var spendMonth time.Time
		var totalSpent decimal.Decimal
		if err := spendRows.Scan(&catID, &spendMonth, &totalSpent); err != nil {
			return nil, fmt.Errorf("failed to scan trailing monthly spend: %w", err)
		}

		normMonth := NormalizeYearMonth(spendMonth)
		bucket := monthlySpendByCat[catID]
		switch {
		case normMonth.Equal(m1):
			bucket[0] = totalSpent
		case normMonth.Equal(m2):
			bucket[1] = totalSpent
		case normMonth.Equal(m3):
			bucket[2] = totalSpent
		}
		monthlySpendByCat[catID] = bucket
	}
	if err := spendRows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating trailing monthly spend: %w", err)
	}

	recs := make([]SpendRecommendation, 0, len(cats))
	for _, cat := range cats {
		spends := monthlySpendByCat[cat.id]
		rec := EvaluateCategorySpendRecommendation(
			cat.id,
			cat.name,
			cat.planned,
			spends[0],
			spends[1],
			spends[2],
		)
		if cat.dismissed {
			rec.ShouldPrompt = false
		}
		recs = append(recs, rec)
	}
	return recs, nil
}

// DismissSpendRecommendationDTO is the request payload for POST /api/v1/budget/recommendations/dismiss.
type DismissSpendRecommendationDTO struct {
	CategoryID string `json:"category_id"`
	YearMonth  string `json:"year_month"`
}

// DismissSpendRecommendation handles POST /api/v1/budget/recommendations/dismiss.
func (h *Handler) DismissSpendRecommendation(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto DismissSpendRecommendationDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	catID, err := uuid.Parse(strings.TrimSpace(dto.CategoryID))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_category_id")
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format, expected YYYY-MM")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		tag, execErr := tx.Exec(r.Context(), `
			UPDATE monthly_category_budgets
			SET recommendation_dismissed_at = NOW(),
			    updated_at = NOW()
			WHERE workspace_id = $1
			  AND category_id = $2
			  AND year_month = $3::date
		`, wsID, catID, ym)
		if execErr != nil {
			return execErr
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "category_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_dismiss_spend_recommendation")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "dismissed"})
}

// GetSpendRecommendations handles GET /api/v1/budget/recommendations.
func (h *Handler) GetSpendRecommendations(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	ym, err := parseMonthParam(r.URL.Query().Get("month"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid month format, expected YYYY-MM")
		return
	}

	onlyPrompt := false
	if rawOnlyPrompt := strings.TrimSpace(r.URL.Query().Get("only_prompt")); rawOnlyPrompt != "" {
		parsed, parseErr := strconv.ParseBool(rawOnlyPrompt)
		if parseErr != nil {
			writeErr(w, http.StatusBadRequest, "invalid only_prompt flag, expected true or false")
			return
		}
		onlyPrompt = parsed
	}

	var recs []SpendRecommendation
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		var txErr error
		recs, txErr = ComputeSpendRecommendations(r.Context(), tx, wsID, ym)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_compute_spend_recommendations")
		return
	}

	if onlyPrompt {
		filtered := make([]SpendRecommendation, 0, len(recs))
		for _, rec := range recs {
			if rec.ShouldPrompt {
				filtered = append(filtered, rec)
			}
		}
		recs = filtered
	}

	writeJSON(w, http.StatusOK, recs)
}
