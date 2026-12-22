package insights

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type linkedDebtAccount struct {
	ID              uuid.UUID
	Name            string
	Type            string
	CardMode        string
	SyncProvider    string
	InstitutionName string
	CurrentBalance  decimal.Decimal
	InitialBaseline decimal.Decimal
	APRPercentage   decimal.Decimal
	CategoryID      uuid.UUID
	CategoryName    string
	GroupName       string
}

type debtAccountSnapshotRow struct {
	AccountID uuid.UUID
	Month     time.Time
	Balance   decimal.Decimal
}

type debtCategoryMonthBudget struct {
	CategoryID uuid.UUID
	Month      time.Time
	Planned    decimal.Decimal
}

type debtCategoryMonthActual struct {
	CategoryID uuid.UUID
	Month      time.Time
	Actual     decimal.Decimal
}

// ComputeDebtPaydown loads linked debt accounts, their monthly balance snapshots,
// and their linked category's planned and actual payments across the requested timeframe.
func ComputeDebtPaydown(
	ctx context.Context,
	tx pgx.Tx,
	now time.Time,
	window TimeframeWindow,
	accountIDFilter *uuid.UUID,
	categoryIDFilter *uuid.UUID,
) (*DebtPaydownResponse, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	accounts, err := loadLinkedDebtAccounts(ctx, tx, wsID, accountIDFilter, categoryIDFilter)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return &DebtPaydownResponse{
			Timeframe:          window,
			TotalCurrentDebt:   decimal.Zero,
			TotalPeriodPaid:    decimal.Zero,
			TotalPeriodPlanned: decimal.Zero,
			Items:              []LinkedDebtPaydownItem{},
		}, nil
	}

	accountIDs := make([]uuid.UUID, 0, len(accounts))
	categoryIDs := make([]uuid.UUID, 0, len(accounts))
	seenCats := make(map[uuid.UUID]struct{}, len(accounts))
	for _, a := range accounts {
		accountIDs = append(accountIDs, a.ID)
		if _, ok := seenCats[a.CategoryID]; !ok {
			seenCats[a.CategoryID] = struct{}{}
			categoryIDs = append(categoryIDs, a.CategoryID)
		}
	}

	startMonth := NormalizeSnapshotMonth(window.Start)
	endMonth := NormalizeSnapshotMonth(window.End)

	snapshots, err := loadDebtAccountSnapshots(ctx, tx, wsID, accountIDs, endMonth)
	if err != nil {
		return nil, err
	}

	budgets, err := loadDebtCategoryPlanned(ctx, tx, wsID, categoryIDs, startMonth, endMonth)
	if err != nil {
		return nil, err
	}

	actuals, err := loadDebtCategoryActuals(ctx, tx, wsID, categoryIDs, startMonth, endMonth)
	if err != nil {
		return nil, err
	}

	return BuildDebtPaydown(now, window, accounts, snapshots, budgets, actuals), nil
}

func loadLinkedDebtAccounts(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	accountIDFilter *uuid.UUID,
	categoryIDFilter *uuid.UUID,
) ([]linkedDebtAccount, error) {
	query := `
		SELECT a.id,
		       a.name,
		       a.type::text,
		       a.card_mode::text,
		       CASE
		           WHEN pa.plaid_account_id IS NOT NULL THEN 'plaid'
		           WHEN sa.stripe_account_id IS NOT NULL THEN 'stripe'
		           WHEN a.external_account_id IS NOT NULL OR sf.linked_count > 0 OR a.simplefin_org_key IS NOT NULL THEN 'simplefin'
		           ELSE 'manual'
		       END,
		       COALESCE(NULLIF(pi.institution_name, ''), NULLIF(sa.institution_name, ''), '') AS institution_name,
		       a.current_balance,
		       a.initial_debt_baseline,
		       a.apr_percentage,
		       a.debt_payoff_category_id,
		       c.name,
		       COALESCE(c.group_name, '')
		FROM accounts a
		INNER JOIN categories c
		        ON c.id = a.debt_payoff_category_id
		       AND c.workspace_id = a.workspace_id
		LEFT JOIN plaid_accounts pa
		        ON pa.budget_account_id = a.id AND pa.workspace_id = a.workspace_id
		LEFT JOIN plaid_items pi
		        ON pi.id = pa.plaid_item_id AND pi.status <> 'removed'
		LEFT JOIN stripe_fc_accounts sa
		        ON sa.budget_account_id = a.id AND sa.workspace_id = a.workspace_id AND sa.status <> 'removed'
		LEFT JOIN (
		        SELECT budget_account_id, COUNT(*)::int AS linked_count
		        FROM simplefin_account_links
		        WHERE workspace_id = $1
		        GROUP BY budget_account_id
		) sf ON sf.budget_account_id = a.id
		WHERE a.workspace_id = $1
		  AND a.debt_payoff_category_id IS NOT NULL
		  AND (
		      a.type = 'loan'
		      OR (a.type = 'credit_card' AND a.card_mode = 'DEBT_PAYDOWN')
		  )
	`
	args := []any{wsID}
	if accountIDFilter != nil {
		args = append(args, *accountIDFilter)
		query += fmt.Sprintf(" AND a.id = $%d", len(args))
	}
	if categoryIDFilter != nil {
		args = append(args, *categoryIDFilter)
		query += fmt.Sprintf(" AND a.debt_payoff_category_id = $%d", len(args))
	}
	query += " ORDER BY CASE WHEN a.type = 'loan' THEN 0 ELSE 1 END, a.name ASC"

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to load linked debt accounts: %w", err)
	}
	defer rows.Close()

	out := make([]linkedDebtAccount, 0)
	for rows.Next() {
		var a linkedDebtAccount
		if err := rows.Scan(
			&a.ID,
			&a.Name,
			&a.Type,
			&a.CardMode,
			&a.SyncProvider,
			&a.InstitutionName,
			&a.CurrentBalance,
			&a.InitialBaseline,
			&a.APRPercentage,
			&a.CategoryID,
			&a.CategoryName,
			&a.GroupName,
		); err != nil {
			return nil, fmt.Errorf("failed to scan linked debt account: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating linked debt accounts: %w", err)
	}
	return out, nil
}

func loadDebtAccountSnapshots(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	accountIDs []uuid.UUID,
	endMonth time.Time,
) ([]debtAccountSnapshotRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT account_id, snapshot_month, balance
		FROM account_balance_snapshots
		WHERE workspace_id = $1
		  AND account_id = ANY($2)
		  AND snapshot_month <= $3::date
		ORDER BY account_id, snapshot_month ASC
	`, wsID, accountIDs, endMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load debt account snapshots: %w", err)
	}
	defer rows.Close()

	out := make([]debtAccountSnapshotRow, 0)
	for rows.Next() {
		var r debtAccountSnapshotRow
		if err := rows.Scan(&r.AccountID, &r.Month, &r.Balance); err != nil {
			return nil, fmt.Errorf("failed to scan debt account snapshot: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating debt account snapshots: %w", err)
	}
	return out, nil
}

func loadDebtCategoryPlanned(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	categoryIDs []uuid.UUID,
	startMonth time.Time,
	endMonth time.Time,
) ([]debtCategoryMonthBudget, error) {
	type catMonthKey struct {
		catID uuid.UUID
		month string
	}
	plannedByKey := make(map[catMonthKey]decimal.Decimal)

	bRows, err := tx.Query(ctx, `
		SELECT category_id, year_month, original_planned
		FROM monthly_category_budgets
		WHERE workspace_id = $1
		  AND category_id = ANY($2)
		  AND year_month >= $3::date
		  AND year_month <= $4::date
	`, wsID, categoryIDs, startMonth, endMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load debt category planned budgets: %w", err)
	}
	defer bRows.Close()

	for bRows.Next() {
		var catID uuid.UUID
		var ym time.Time
		var planned decimal.Decimal
		if err := bRows.Scan(&catID, &ym, &planned); err != nil {
			return nil, fmt.Errorf("failed to scan debt category planned budget: %w", err)
		}
		k := catMonthKey{catID: catID, month: NormalizeSnapshotMonth(ym).Format("2006-01")}
		plannedByKey[k] = plannedByKey[k].Add(planned)
	}
	if err := bRows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating debt category planned budgets: %w", err)
	}

	rRows, err := tx.Query(ctx, `
		SELECT cat_id, year_month, COALESCE(SUM(in_amt - out_amt), 0) AS net_realloc
		FROM (
			SELECT to_category_id AS cat_id, year_month, amount AS in_amt, 0::numeric(12,2) AS out_amt
			FROM budget_reallocations
			WHERE workspace_id = $1
			  AND to_category_id = ANY($2)
			  AND year_month >= $3::date
			  AND year_month <= $4::date
			  AND is_rollover_sweep = FALSE
			UNION ALL
			SELECT from_category_id AS cat_id, year_month, 0::numeric(12,2) AS in_amt, amount AS out_amt
			FROM budget_reallocations
			WHERE workspace_id = $1
			  AND from_category_id = ANY($2)
			  AND year_month >= $3::date
			  AND year_month <= $4::date
			  AND is_rollover_sweep = FALSE
		) agg
		GROUP BY cat_id, year_month
	`, wsID, categoryIDs, startMonth, endMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load debt category reallocations: %w", err)
	}
	defer rRows.Close()

	for rRows.Next() {
		var catID uuid.UUID
		var ym time.Time
		var netRealloc decimal.Decimal
		if err := rRows.Scan(&catID, &ym, &netRealloc); err != nil {
			return nil, fmt.Errorf("failed to scan debt category reallocation: %w", err)
		}
		k := catMonthKey{catID: catID, month: NormalizeSnapshotMonth(ym).Format("2006-01")}
		plannedByKey[k] = plannedByKey[k].Add(netRealloc)
	}
	if err := rRows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating debt category reallocations: %w", err)
	}

	out := make([]debtCategoryMonthBudget, 0, len(plannedByKey))
	for k, amt := range plannedByKey {
		m, _ := time.Parse("2006-01", k.month)
		out = append(out, debtCategoryMonthBudget{
			CategoryID: k.catID,
			Month:      m,
			Planned:    amt.Round(2),
		})
	}
	return out, nil
}

func loadDebtCategoryActuals(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	categoryIDs []uuid.UUID,
	startMonth time.Time,
	endMonth time.Time,
) ([]debtCategoryMonthActual, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.category_id,
		       COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) AS pay_month,
		       COALESCE(SUM(-t.amount), 0) AS net_paid
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND a.is_on_budget = TRUE
		  AND t.is_transfer = FALSE
		  AND t.is_debt_credit_excluded = FALSE
		  AND t.category_id = ANY($2)
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $3::date
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) <= $4::date
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
		GROUP BY t.category_id, pay_month
		ORDER BY pay_month ASC
	`, wsID, categoryIDs, startMonth, endMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load debt category actual payments: %w", err)
	}
	defer rows.Close()

	out := make([]debtCategoryMonthActual, 0)
	for rows.Next() {
		var r debtCategoryMonthActual
		if err := rows.Scan(&r.CategoryID, &r.Month, &r.Actual); err != nil {
			return nil, fmt.Errorf("failed to scan debt category actual payment: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating debt category actual payments: %w", err)
	}
	return out, nil
}

// BuildDebtPaydown constructs the DebtPaydownResponse from pre-loaded domain data.
func BuildDebtPaydown(
	now time.Time,
	window TimeframeWindow,
	accounts []linkedDebtAccount,
	snapshots []debtAccountSnapshotRow,
	budgets []debtCategoryMonthBudget,
	actuals []debtCategoryMonthActual,
) *DebtPaydownResponse {
	u := now.UTC()
	currentMonth := NormalizeSnapshotMonth(u)
	startMonth := NormalizeSnapshotMonth(window.Start)
	endMonth := NormalizeSnapshotMonth(window.End)
	if endMonth.Before(startMonth) {
		endMonth = startMonth
	}

	months := make([]time.Time, 0, 12)
	for m := startMonth; !m.After(endMonth); m = m.AddDate(0, 1, 0) {
		months = append(months, m)
	}

	snapsByAcct := make(map[uuid.UUID][]debtAccountSnapshotRow)
	for _, s := range snapshots {
		s.Month = NormalizeSnapshotMonth(s.Month)
		snapsByAcct[s.AccountID] = append(snapsByAcct[s.AccountID], s)
	}
	for id := range snapsByAcct {
		sort.Slice(snapsByAcct[id], func(i, j int) bool {
			return snapsByAcct[id][i].Month.Before(snapsByAcct[id][j].Month)
		})
	}

	type catMonth struct {
		catID uuid.UUID
		month string
	}
	plannedMap := make(map[catMonth]decimal.Decimal, len(budgets))
	for _, b := range budgets {
		k := catMonth{catID: b.CategoryID, month: NormalizeSnapshotMonth(b.Month).Format("2006-01")}
		plannedMap[k] = plannedMap[k].Add(b.Planned).Round(2)
	}
	actualMap := make(map[catMonth]decimal.Decimal, len(actuals))
	for _, a := range actuals {
		k := catMonth{catID: a.CategoryID, month: NormalizeSnapshotMonth(a.Month).Format("2006-01")}
		actualMap[k] = actualMap[k].Add(a.Actual).Round(2)
	}

	items := make([]LinkedDebtPaydownItem, 0, len(accounts))
	totalCurrentDebt := decimal.Zero
	totalPeriodPaid := decimal.Zero
	totalPeriodPlanned := decimal.Zero
	// Planned and actual payments are tracked per budget category, so several
	// accounts sharing one category must contribute their period totals only
	// once; otherwise the response totals double-count shared categories.
	countedPeriodCats := make(map[uuid.UUID]struct{}, len(accounts))

	for _, acct := range accounts {
		currentDebt := debtOwedFromBalance(acct.CurrentBalance)
		acctSnaps := snapsByAcct[acct.ID]

		snapByMonth := make(map[string]decimal.Decimal, len(acctSnaps))
		earliestHistDebt := decimal.Zero
		hasEarliestHist := false
		priorKnownDebt := decimal.Zero
		hasPriorKnown := false

		for _, s := range acctSnaps {
			d := debtOwedFromBalance(s.Balance)
			if !hasEarliestHist {
				earliestHistDebt = d
				hasEarliestHist = true
			}
			if s.Month.Before(startMonth) {
				priorKnownDebt = d
				hasPriorKnown = true
			}
			snapByMonth[s.Month.Format("2006-01")] = d
		}

		series := make([]DebtPaydownMonthPoint, 0, len(months))
		lastKnown := priorKnownDebt
		hasLastKnown := hasPriorKnown
		periodTotalPlanned := decimal.Zero
		periodTotalPaid := decimal.Zero
		nonZeroPaidSum := decimal.Zero
		nonZeroPaidMonths := 0
		currentMonthPlanned := decimal.Zero

		firstKnownDebt := decimal.Zero
		hasFirstKnownInWindow := false
		lastKnownInWindow := currentDebt

		for _, m := range months {
			mKey := m.Format("2006-01")
			cmKey := catMonth{catID: acct.CategoryID, month: mKey}
			planned := plannedMap[cmKey]
			actual := actualMap[cmKey]
			if planned.IsNegative() {
				planned = decimal.Zero
			}
			if actual.IsNegative() {
				actual = decimal.Zero
			}

			periodTotalPlanned = periodTotalPlanned.Add(planned)
			periodTotalPaid = periodTotalPaid.Add(actual)
			if actual.IsPositive() {
				nonZeroPaidSum = nonZeroPaidSum.Add(actual)
				nonZeroPaidMonths++
			}
			if m.Equal(currentMonth) {
				currentMonthPlanned = planned
			}

			isLive := m.Equal(currentMonth)
			balOwed := decimal.Zero
			hasSnap := false

			if isLive {
				balOwed = currentDebt
				hasSnap = true
				lastKnown = currentDebt
				hasLastKnown = true
			} else if d, ok := snapByMonth[mKey]; ok {
				balOwed = d
				hasSnap = true
				lastKnown = d
				hasLastKnown = true
			} else if hasLastKnown {
				balOwed = lastKnown
			}

			if hasSnap || hasLastKnown {
				if !hasFirstKnownInWindow {
					firstKnownDebt = balOwed
					hasFirstKnownInWindow = true
				}
				lastKnownInWindow = balOwed
			}

			series = append(series, DebtPaydownMonthPoint{
				Month:          mKey,
				Label:          m.Format("Jan '06"),
				BalanceOwed:    balOwed.Round(2),
				PlannedPayment: planned.Round(2),
				ActualPayment:  actual.Round(2),
				HasSnapshot:    hasSnap,
				IsLive:         isLive,
			})
		}

		baseline := acct.InitialBaseline.Round(2)
		if !baseline.IsPositive() {
			if hasEarliestHist && earliestHistDebt.IsPositive() {
				baseline = earliestHistDebt
			} else {
				baseline = currentDebt
			}
		}

		paidOffAmount := baseline.Sub(currentDebt).Round(2)
		if paidOffAmount.IsNegative() {
			paidOffAmount = decimal.Zero
		}
		var paidOffPct *float64
		if baseline.IsPositive() {
			pct, _ := paidOffAmount.Div(baseline).Mul(decimal.NewFromInt(100)).Round(1).Float64()
			paidOffPct = &pct
		}

		periodBalanceChange := decimal.Zero
		if hasFirstKnownInWindow {
			periodBalanceChange = lastKnownInWindow.Sub(firstKnownDebt).Round(2)
		}

		avgPayment := decimal.Zero
		if nonZeroPaidMonths > 0 {
			avgPayment = nonZeroPaidSum.Div(decimal.NewFromInt(int64(nonZeroPaidMonths))).Round(2)
		} else if currentMonthPlanned.IsPositive() {
			avgPayment = currentMonthPlanned.Round(2)
		}

		payoffMonths, payoffDate, payoffStatus := estimatePayoffTimeline(u, currentDebt, acct.APRPercentage, avgPayment)

		items = append(items, LinkedDebtPaydownItem{
			AccountID:             acct.ID,
			AccountName:           acct.Name,
			AccountType:           acct.Type,
			CardMode:              acct.CardMode,
			SyncProvider:          acct.SyncProvider,
			InstitutionName:       acct.InstitutionName,
			CategoryID:            acct.CategoryID,
			CategoryName:          acct.CategoryName,
			GroupName:             acct.GroupName,
			APRPercentage:         acct.APRPercentage.Round(2),
			CurrentDebt:           currentDebt.Round(2),
			InitialBaseline:       baseline.Round(2),
			PaidOffAmount:         paidOffAmount,
			PaidOffPct:            paidOffPct,
			PeriodBalanceChange:   periodBalanceChange,
			PeriodTotalPlanned:    periodTotalPlanned.Round(2),
			PeriodTotalPaid:       periodTotalPaid.Round(2),
			AverageMonthlyPayment: avgPayment,
			EstimatedPayoffMonths: payoffMonths,
			EstimatedPayoffDate:   payoffDate,
			PayoffStatus:          payoffStatus,
			Series:                series,
		})

		totalCurrentDebt = totalCurrentDebt.Add(currentDebt)
		if _, counted := countedPeriodCats[acct.CategoryID]; !counted {
			countedPeriodCats[acct.CategoryID] = struct{}{}
			totalPeriodPaid = totalPeriodPaid.Add(periodTotalPaid)
			totalPeriodPlanned = totalPeriodPlanned.Add(periodTotalPlanned)
		}
	}

	return &DebtPaydownResponse{
		Timeframe:          window,
		TotalCurrentDebt:   totalCurrentDebt.Round(2),
		TotalPeriodPaid:    totalPeriodPaid.Round(2),
		TotalPeriodPlanned: totalPeriodPlanned.Round(2),
		Items:              items,
	}
}

func debtOwedFromBalance(bal decimal.Decimal) decimal.Decimal {
	if bal.IsNegative() {
		return bal.Abs().Round(2)
	}
	return decimal.Zero
}

func estimatePayoffTimeline(
	now time.Time,
	currentDebt decimal.Decimal,
	apr decimal.Decimal,
	monthlyPayment decimal.Decimal,
) (*int, *string, string) {
	if !currentDebt.IsPositive() {
		zero := 0
		dt := NormalizeSnapshotMonth(now).Format("2006-01")
		return &zero, &dt, PayoffStatusPaidOff
	}

	b, _ := currentDebt.Float64()
	p, _ := monthlyPayment.Float64()
	a, _ := apr.Float64()

	if p <= 0 {
		return nil, nil, PayoffStatusNeedsPaymentData
	}

	var months int
	if a <= 0 {
		months = int(math.Ceil(b / p))
	} else {
		r := (a / 100.0) / 12.0
		monthlyInterest := b * r
		if p <= monthlyInterest {
			return nil, nil, PayoffStatusBelowInterest
		}
		n := -math.Log(1.0-(r*b)/p) / math.Log(1.0+r)
		months = int(math.Ceil(n))
	}
	if months < 1 {
		months = 1
	}
	payoffDate := NormalizeSnapshotMonth(now).AddDate(0, months, 0).Format("2006-01")
	return &months, &payoffDate, PayoffStatusOnTrack
}
