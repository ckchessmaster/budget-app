package insights

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type driftMonthBaseline struct {
	CategoryID      uuid.UUID
	CategoryName    string
	GroupName       string
	YearMonth       time.Time
	OriginalPlanned decimal.Decimal
}

type driftMonthRealloc struct {
	CategoryID   uuid.UUID
	CategoryName string
	GroupName    string
	YearMonth    time.Time
	ReallocIn    decimal.Decimal
	ReallocOut   decimal.Decimal
}

type driftMonthSpend struct {
	CategoryID   uuid.UUID
	CategoryName string
	GroupName    string
	YearMonth    time.Time
	NetSpent     decimal.Decimal
}

func monthKeyUTC(t time.Time) string {
	return t.UTC().Format("2006-01")
}

func countInclusiveMonths(startMonth, endMonth time.Time) int {
	s := NormalizeSnapshotMonth(startMonth)
	e := NormalizeSnapshotMonth(endMonth)
	if e.Before(s) {
		return 1
	}
	return (e.Year()-s.Year())*12 + int(e.Month()-s.Month()) + 1
}

func loadPlanDriftInputs(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	startMonth, endMonth time.Time,
) ([]driftMonthBaseline, []driftMonthRealloc, []driftMonthSpend, error) {
	nextMonth := endMonth.AddDate(0, 1, 0)

	// 1. Baselines from monthly_category_budgets
	bRows, err := tx.Query(ctx, `
		SELECT mcb.category_id,
		       COALESCE(NULLIF(mcb.name, ''), c.name) AS category_name,
		       COALESCE(NULLIF(mcb.group_name, ''), c.group_name) AS group_name,
		       mcb.year_month,
		       mcb.original_planned
		FROM monthly_category_budgets mcb
		INNER JOIN categories c
		        ON c.id = mcb.category_id
		       AND c.workspace_id = mcb.workspace_id
		WHERE mcb.workspace_id = $1
		  AND mcb.year_month >= $2::date
		  AND mcb.year_month <= $3::date
		ORDER BY mcb.year_month ASC
	`, wsID, startMonth, endMonth)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query drift baselines: %w", err)
	}
	defer bRows.Close()

	baselines := make([]driftMonthBaseline, 0)
	for bRows.Next() {
		var row driftMonthBaseline
		if err := bRows.Scan(
			&row.CategoryID,
			&row.CategoryName,
			&row.GroupName,
			&row.YearMonth,
			&row.OriginalPlanned,
		); err != nil {
			return nil, nil, nil, fmt.Errorf("scan drift baseline: %w", err)
		}
		baselines = append(baselines, row)
	}
	if err := bRows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("iterate drift baselines: %w", err)
	}

	// 2. Non-sweep reallocations (CATEGORY, LEFT_TO_BUDGET, SAVINGS_DRAW)
	rRows, err := tx.Query(ctx, `
		SELECT agg.cat_id,
		       COALESCE(c.name, 'Uncategorized') AS category_name,
		       COALESCE(c.group_name, '') AS group_name,
		       agg.year_month,
		       COALESCE(SUM(agg.in_amt), 0) AS realloc_in,
		       COALESCE(SUM(agg.out_amt), 0) AS realloc_out
		FROM (
			SELECT to_category_id AS cat_id,
			       year_month,
			       amount AS in_amt,
			       0::numeric(12,2) AS out_amt
			FROM budget_reallocations
			WHERE workspace_id = $1
			  AND year_month >= $2::date
			  AND year_month <= $3::date
			  AND is_rollover_sweep = FALSE
			  AND to_category_id IS NOT NULL
			UNION ALL
			SELECT from_category_id AS cat_id,
			       year_month,
			       0::numeric(12,2) AS in_amt,
			       amount AS out_amt
			FROM budget_reallocations
			WHERE workspace_id = $1
			  AND year_month >= $2::date
			  AND year_month <= $3::date
			  AND is_rollover_sweep = FALSE
			  AND from_category_id IS NOT NULL
		) agg
		INNER JOIN categories c
		        ON c.id = agg.cat_id
		       AND c.workspace_id = $1
		GROUP BY agg.cat_id, c.name, c.group_name, agg.year_month
	`, wsID, startMonth, endMonth)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query drift reallocations: %w", err)
	}
	defer rRows.Close()

	reallocs := make([]driftMonthRealloc, 0)
	for rRows.Next() {
		var row driftMonthRealloc
		if err := rRows.Scan(
			&row.CategoryID,
			&row.CategoryName,
			&row.GroupName,
			&row.YearMonth,
			&row.ReallocIn,
			&row.ReallocOut,
		); err != nil {
			return nil, nil, nil, fmt.Errorf("scan drift reallocation: %w", err)
		}
		reallocs = append(reallocs, row)
	}
	if err := rRows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("iterate drift reallocations: %w", err)
	}

	// 3. On-budget leaf transaction spend per category and budget month
	sRows, err := tx.Query(ctx, `
		SELECT t.category_id,
		       COALESCE(c.name, 'Uncategorized') AS category_name,
		       COALESCE(c.group_name, '') AS group_name,
		       COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) AS spend_month,
		       COALESCE(SUM(-t.amount), 0) AS net_spent
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		INNER JOIN categories c ON c.id = t.category_id AND c.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND t.category_id IS NOT NULL
		  AND t.is_transfer = FALSE
		  AND a.is_on_budget = TRUE
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $2::date
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $3::date
		GROUP BY t.category_id, c.name, c.group_name,
		         COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date)
	`, wsID, startMonth, nextMonth)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query drift spend: %w", err)
	}
	defer sRows.Close()

	spends := make([]driftMonthSpend, 0)
	for sRows.Next() {
		var row driftMonthSpend
		if err := sRows.Scan(
			&row.CategoryID,
			&row.CategoryName,
			&row.GroupName,
			&row.YearMonth,
			&row.NetSpent,
		); err != nil {
			return nil, nil, nil, fmt.Errorf("scan drift spend: %w", err)
		}
		spends = append(spends, row)
	}
	if err := sRows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("iterate drift spend: %w", err)
	}

	return baselines, reallocs, spends, nil
}

// BuildPlanDrift deterministically computes category plan-vs.-reality drift and chronic drift callouts.
func BuildPlanDrift(
	startMonth, endMonth time.Time,
	baselines []driftMonthBaseline,
	reallocs []driftMonthRealloc,
	spends []driftMonthSpend,
) PlanDriftSummary {
	type monthAccum struct {
		hasBudget       bool
		originalPlanned decimal.Decimal
		reallocIn       decimal.Decimal
		reallocOut      decimal.Decimal
		actualSpent     decimal.Decimal
	}
	type catAccum struct {
		id              uuid.UUID
		name            string
		group           string
		latestBaseMonth time.Time
		months          map[string]*monthAccum
	}

	cats := make(map[uuid.UUID]*catAccum)
	ensureCat := func(id uuid.UUID, name, group string) *catAccum {
		c, ok := cats[id]
		if !ok {
			c = &catAccum{
				id:     id,
				name:   name,
				group:  group,
				months: make(map[string]*monthAccum),
			}
			cats[id] = c
		} else {
			if c.name == "" && name != "" {
				c.name = name
			}
			if c.group == "" && group != "" {
				c.group = group
			}
		}
		return c
	}
	ensureMonth := func(c *catAccum, ym time.Time) *monthAccum {
		k := monthKeyUTC(ym)
		m, ok := c.months[k]
		if !ok {
			m = &monthAccum{}
			c.months[k] = m
		}
		return m
	}

	for _, b := range baselines {
		c := ensureCat(b.CategoryID, b.CategoryName, b.GroupName)
		ym := NormalizeSnapshotMonth(b.YearMonth)
		if !ym.Before(c.latestBaseMonth) {
			c.latestBaseMonth = ym
			if b.CategoryName != "" {
				c.name = b.CategoryName
			}
			if b.GroupName != "" {
				c.group = b.GroupName
			}
		}
		m := ensureMonth(c, ym)
		m.hasBudget = true
		m.originalPlanned = m.originalPlanned.Add(b.OriginalPlanned)
	}

	for _, r := range reallocs {
		c := ensureCat(r.CategoryID, r.CategoryName, r.GroupName)
		m := ensureMonth(c, r.YearMonth)
		m.reallocIn = m.reallocIn.Add(r.ReallocIn)
		m.reallocOut = m.reallocOut.Add(r.ReallocOut)
	}

	for _, s := range spends {
		c := ensureCat(s.CategoryID, s.CategoryName, s.GroupName)
		m := ensureMonth(c, s.YearMonth)
		m.actualSpent = m.actualSpent.Add(s.NetSpent)
	}

	rows := make([]PlanDriftCategoryRow, 0, len(cats))
	callouts := make([]ChronicDriftCallout, 0)
	totalReallocated := decimal.Zero
	chronicCount := 0
	donorCount := 0

	for _, c := range cats {
		origTotal := decimal.Zero
		inTotal := decimal.Zero
		outTotal := decimal.Zero
		spentTotal := decimal.Zero
		budgetedMonths := 0
		exceededMonths := 0
		totalOverage := decimal.Zero

		for _, m := range c.months {
			origTotal = origTotal.Add(m.originalPlanned)
			inTotal = inTotal.Add(m.reallocIn)
			outTotal = outTotal.Add(m.reallocOut)
			spentTotal = spentTotal.Add(m.actualSpent)

			if m.hasBudget {
				budgetedMonths++
				netMonth := m.reallocIn.Sub(m.reallocOut)
				effMonth := m.originalPlanned.Add(netMonth)
				if effMonth.GreaterThan(m.originalPlanned) || m.actualSpent.GreaterThan(m.originalPlanned) {
					exceededMonths++
					peak := effMonth
					if m.actualSpent.GreaterThan(peak) {
						peak = m.actualSpent
					}
					totalOverage = totalOverage.Add(peak.Sub(m.originalPlanned))
				}
			}
		}

		if origTotal.IsZero() && inTotal.IsZero() && outTotal.IsZero() && spentTotal.IsZero() {
			continue
		}

		origTotal = origTotal.Round(2)
		inTotal = inTotal.Round(2)
		outTotal = outTotal.Round(2)
		netDrift := inTotal.Sub(outTotal).Round(2)
		effTotal := origTotal.Add(netDrift).Round(2)
		spentTotal = spentTotal.Round(2)

		totalReallocated = totalReallocated.Add(inTotal)

		exceededPct := decimal.Zero
		if budgetedMonths > 0 {
			exceededPct = decimal.NewFromInt(int64(exceededMonths * 100)).
				Div(decimal.NewFromInt(int64(budgetedMonths))).
				Round(1)
		}

		avgOverage := decimal.Zero
		if exceededMonths > 0 {
			avgOverage = totalOverage.
				Div(decimal.NewFromInt(int64(exceededMonths))).
				Round(2)
		}

		isChronic := budgetedMonths >= 1 && exceededMonths*2 >= budgetedMonths
		isDonor := netDrift.IsNegative()

		if isChronic {
			chronicCount++
			callouts = append(callouts, ChronicDriftCallout{
				CategoryID:        c.id,
				CategoryName:      c.name,
				GroupName:         c.group,
				ExceededMonths:    exceededMonths,
				BudgetedMonths:    budgetedMonths,
				ExceededPct:       exceededPct,
				AvgMonthlyOverage: avgOverage,
				NetDriftDelta:     netDrift,
			})
		}
		if isDonor {
			donorCount++
		}

		rows = append(rows, PlanDriftCategoryRow{
			CategoryID:        c.id,
			CategoryName:      c.name,
			GroupName:         c.group,
			OriginalPlanned:   origTotal,
			ReallocationsIn:   inTotal,
			ReallocationsOut:  outTotal,
			NetDriftDelta:     netDrift,
			EffectiveTarget:   effTotal,
			ActualSpent:       spentTotal,
			BudgetedMonths:    budgetedMonths,
			ExceededMonths:    exceededMonths,
			ExceededPct:       exceededPct,
			AvgMonthlyOverage: avgOverage,
			IsChronicDrift:    isChronic,
			IsDonor:           isDonor,
		})
	}

	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].NetDriftDelta.Equal(rows[j].NetDriftDelta) {
			return rows[i].NetDriftDelta.GreaterThan(rows[j].NetDriftDelta)
		}
		overI := rows[i].ActualSpent.Sub(rows[i].OriginalPlanned)
		overJ := rows[j].ActualSpent.Sub(rows[j].OriginalPlanned)
		if !overI.Equal(overJ) {
			return overI.GreaterThan(overJ)
		}
		if !rows[i].ActualSpent.Equal(rows[j].ActualSpent) {
			return rows[i].ActualSpent.GreaterThan(rows[j].ActualSpent)
		}
		return rows[i].CategoryName < rows[j].CategoryName
	})

	sort.Slice(callouts, func(i, j int) bool {
		if !callouts[i].AvgMonthlyOverage.Equal(callouts[j].AvgMonthlyOverage) {
			return callouts[i].AvgMonthlyOverage.GreaterThan(callouts[j].AvgMonthlyOverage)
		}
		if callouts[i].ExceededMonths != callouts[j].ExceededMonths {
			return callouts[i].ExceededMonths > callouts[j].ExceededMonths
		}
		return callouts[i].CategoryName < callouts[j].CategoryName
	})

	return PlanDriftSummary{
		MonthCount:       countInclusiveMonths(startMonth, endMonth),
		ChronicCount:     chronicCount,
		DonorCount:       donorCount,
		TotalReallocated: totalReallocated.Round(2),
		Callouts:         callouts,
		Categories:       rows,
	}
}

// ComputeDriftAndMerchants loads Plan-vs.-Reality Drift and Top Merchants insights inside a workspace transaction.
func ComputeDriftAndMerchants(
	ctx context.Context,
	tx pgx.Tx,
	now time.Time,
	window TimeframeWindow,
	merchantLimit int,
) (*DriftAndMerchantsResponse, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("resolve active workspace: %w", err)
	}

	startMonth := NormalizeSnapshotMonth(window.Start)
	endMonth := NormalizeSnapshotMonth(window.End)

	baselines, reallocs, spends, err := loadPlanDriftInputs(ctx, tx, wsID, startMonth, endMonth)
	if err != nil {
		return nil, err
	}
	planDrift := BuildPlanDrift(startMonth, endMonth, baselines, reallocs, spends)

	parents, childrenByParent, err := loadMerchantSpendInputs(ctx, tx, wsID, window.Start, window.End)
	if err != nil {
		return nil, err
	}
	merchantSpend := BuildMerchantSpend(parents, childrenByParent, merchantLimit)

	return &DriftAndMerchantsResponse{
		AsOfDate:      now.UTC().Format("2006-01-02"),
		Timeframe:     window,
		PlanDrift:     planDrift,
		MerchantSpend: merchantSpend,
	}, nil
}
