package insights

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// ResolveTimeframe parses preset and optional start_date/end_date strings into a normalized UTC date window.
func ResolveTimeframe(now time.Time, presetRaw, startRaw, endRaw string) (TimeframeWindow, error) {
	u := now.UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	currentMonth := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)

	trimmed := strings.ToUpper(strings.TrimSpace(presetRaw))
	if trimmed == "" {
		trimmed = string(PresetYTD)
	}

	var start, end time.Time
	var preset TimeframePreset

	switch TimeframePreset(trimmed) {
	case PresetYTD:
		preset = PresetYTD
		start = time.Date(u.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
		end = today
	case Preset3M:
		preset = Preset3M
		start = currentMonth.AddDate(0, -2, 0)
		end = today
	case Preset6M:
		preset = Preset6M
		start = currentMonth.AddDate(0, -5, 0)
		end = today
	case Preset12M:
		preset = Preset12M
		start = currentMonth.AddDate(0, -11, 0)
		end = today
	case PresetCustom:
		preset = PresetCustom
		s, err := time.Parse("2006-01-02", strings.TrimSpace(startRaw))
		if err != nil {
			return TimeframeWindow{}, fmt.Errorf("%w: invalid start_date", ErrInvalidTimeframe)
		}
		e, err := time.Parse("2006-01-02", strings.TrimSpace(endRaw))
		if err != nil {
			return TimeframeWindow{}, fmt.Errorf("%w: invalid end_date", ErrInvalidTimeframe)
		}
		start = time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, time.UTC)
		end = time.Date(e.Year(), e.Month(), e.Day(), 0, 0, 0, 0, time.UTC)
		if start.After(end) {
			return TimeframeWindow{}, fmt.Errorf("%w: start_date must be on or before end_date", ErrInvalidTimeframe)
		}
	default:
		return TimeframeWindow{}, fmt.Errorf("%w: unsupported preset %q", ErrInvalidTimeframe, presetRaw)
	}

	return TimeframeWindow{
		Preset:    preset,
		StartDate: start.Format("2006-01-02"),
		EndDate:   end.Format("2006-01-02"),
		Start:     start,
		End:       end,
	}, nil
}

type accountSnapshot struct {
	Type    account.AccountType
	Balance decimal.Decimal
}

func computeBalanceSheetMetrics(accounts []account.Account) (NetWorthMetric, LiquidAssetsMetric, TotalDebtMetric) {
	return computeBalanceSheetMetricsWithManual(accounts, nil)
}

func computeBalanceSheetMetricsWithManual(accounts []account.Account, items []ManualBalanceItem) (NetWorthMetric, LiquidAssetsMetric, TotalDebtMetric) {
	totalAssets := decimal.Zero
	totalDebt := decimal.Zero
	ccDebt := decimal.Zero
	loanDebt := decimal.Zero
	manualLiabilitiesDebt := decimal.Zero
	debtAcctCount := 0

	liquidCash := decimal.Zero
	investments := decimal.Zero
	liquidAcctCount := 0

	for _, a := range accounts {
		bal := a.CurrentBalance
		switch a.Type {
		case account.CreditCard:
			if bal.IsNegative() {
				abs := bal.Abs()
				totalDebt = totalDebt.Add(abs)
				ccDebt = ccDebt.Add(abs)
				debtAcctCount++
			} else if bal.GreaterThan(decimal.Zero) {
				totalAssets = totalAssets.Add(bal)
			}
		case account.Loan:
			if bal.IsNegative() {
				abs := bal.Abs()
				totalDebt = totalDebt.Add(abs)
				loanDebt = loanDebt.Add(abs)
				debtAcctCount++
			} else if bal.GreaterThan(decimal.Zero) {
				totalAssets = totalAssets.Add(bal)
			}
		case account.Checking, account.Savings, account.Cash:
			totalAssets = totalAssets.Add(bal)
			liquidCash = liquidCash.Add(bal)
			liquidAcctCount++
		case account.Investment, account.Crypto:
			totalAssets = totalAssets.Add(bal)
			investments = investments.Add(bal)
			liquidAcctCount++
		}
	}

	for _, item := range items {
		val := item.CurrentValue.Round(2)
		if item.Category.IsAsset() {
			totalAssets = totalAssets.Add(val)
		} else {
			totalDebt = totalDebt.Add(val)
			manualLiabilitiesDebt = manualLiabilitiesDebt.Add(val)
			if val.GreaterThan(decimal.Zero) {
				debtAcctCount++
			}
		}
	}

	totalAssets = totalAssets.Round(2)
	totalDebt = totalDebt.Round(2)
	totalNetWorth := totalAssets.Sub(totalDebt).Round(2)

	liquidCash = liquidCash.Round(2)
	investments = investments.Round(2)
	liquidTotal := liquidCash.Add(investments).Round(2)

	return NetWorthMetric{
		TotalNetWorth: totalNetWorth,
		TotalAssets:   totalAssets,
		TotalDebt:     totalDebt,
	}, LiquidAssetsMetric{
		Total:        liquidTotal,
		LiquidCash:   liquidCash,
		Investments:  investments,
		AccountCount: liquidAcctCount,
	}, TotalDebtMetric{
		Total:                 totalDebt,
		CreditCardDebt:        ccDebt.Round(2),
		LoanDebt:              loanDebt.Round(2),
		ManualLiabilitiesDebt: manualLiabilitiesDebt.Round(2),
		DebtAccountCount:      debtAcctCount,
	}
}

func applyMoMComparison(nw NetWorthMetric, priorSnapshots []accountSnapshot, priorSnapshotMonth *time.Time) NetWorthMetric {
	if len(priorSnapshots) == 0 {
		nw.MoMAvailable = false
		return nw
	}

	priorAssets := decimal.Zero
	priorDebt := decimal.Zero
	for _, s := range priorSnapshots {
		switch s.Type {
		case account.CreditCard, account.Loan:
			if s.Balance.IsNegative() {
				priorDebt = priorDebt.Add(s.Balance.Abs())
			} else if s.Balance.GreaterThan(decimal.Zero) {
				priorAssets = priorAssets.Add(s.Balance)
			}
		default:
			priorAssets = priorAssets.Add(s.Balance)
		}
	}

	priorNW := priorAssets.Round(2).Sub(priorDebt.Round(2)).Round(2)
	return applyMoMFromPriorNetWorth(nw, priorNW, priorSnapshotMonth)
}

func applyMoMFromPriorNetWorth(nw NetWorthMetric, priorNW decimal.Decimal, priorSnapshotMonth *time.Time) NetWorthMetric {
	priorNW = priorNW.Round(2)
	changeAmt := nw.TotalNetWorth.Sub(priorNW).Round(2)

	nw.MoMAvailable = true
	nw.PriorMonthNetWorth = &priorNW
	nw.MoMChangeAmount = &changeAmt
	if priorSnapshotMonth != nil {
		formatted := priorSnapshotMonth.UTC().Format("2006-01-02")
		nw.PriorSnapshotMonth = &formatted
	}
	if !priorNW.IsZero() {
		pct := changeAmt.Div(priorNW.Abs()).Mul(decimal.NewFromInt(100)).Round(1)
		nw.MoMChangePct = &pct
	}

	return nw
}

func buildSavingsRateMetric(netSinkingFundAdditions, investmentContributions, debtPrincipalPaid, totalNetIncome decimal.Decimal) SavingsRateMetric {
	netSinking := netSinkingFundAdditions.Round(2)
	invContrib := investmentContributions.Round(2)
	debtPaid := debtPrincipalPaid.Round(2)
	netIncome := totalNetIncome.Round(2)
	totalSaved := netSinking.Add(invContrib).Add(debtPaid).Round(2)

	if !netIncome.GreaterThan(decimal.Zero) {
		return SavingsRateMetric{
			Available:               false,
			TotalSaved:              totalSaved,
			NetSinkingFundAdditions: netSinking,
			InvestmentContributions: invContrib,
			DebtPrincipalPaid:       debtPaid,
			TotalNetIncome:          netIncome,
			EmptyReason:             "no_income",
		}
	}

	ratePct := totalSaved.Div(netIncome).Mul(decimal.NewFromInt(100)).Round(1)
	return SavingsRateMetric{
		Available:               true,
		RatePct:                 &ratePct,
		TotalSaved:              totalSaved,
		NetSinkingFundAdditions: netSinking,
		InvestmentContributions: invContrib,
		DebtPrincipalPaid:       debtPaid,
		TotalNetIncome:          netIncome,
	}
}

// buildEmergencyRunwayMetric combines all non-SWEEP savings category balances with
// unallocated liquid cash. savingsFundsBalance excludes any balance the user opted out
// of via categories.exclude_from_runway; totalRunwayCash is capped at max(0,
// solvencyBuffer) so it never overstates runway when funds are over-allocated relative
// to cash on hand.
func buildEmergencyRunwayMetric(solvencyBuffer, totalReservedInFunds, excludedFundsBalance decimal.Decimal, options []EssentialCategoryOption) EmergencyRunwayMetric {
	solvencyBuffer = solvencyBuffer.Round(2)
	totalReservedInFunds = totalReservedInFunds.Round(2)
	excludedFundsBalance = excludedFundsBalance.Round(2)

	eligibleFunds := totalReservedInFunds.Sub(excludedFundsBalance)
	if eligibleFunds.IsNegative() {
		eligibleFunds = decimal.Zero.Round(2)
	}
	unreserved := solvencyBuffer.Sub(totalReservedInFunds)

	savingsFunds := eligibleFunds
	unalloc := unreserved
	if unreserved.IsNegative() {
		// Over-allocated: the funds claim more than the cash on hand. No unallocated
		// cash remains, and the displayed savings share is clamped to the buffer.
		unalloc = decimal.Zero.Round(2)
		cap := solvencyBuffer.Sub(excludedFundsBalance)
		if cap.IsNegative() {
			cap = decimal.Zero.Round(2)
		}
		savingsFunds = eligibleFunds
		if savingsFunds.GreaterThan(cap) {
			savingsFunds = cap
		}
	}
	totalRunwayCash := savingsFunds.Add(unalloc).Round(2)
	efBal := savingsFunds

	essentialCount := 0
	bareBonesBurn := decimal.Zero
	for _, opt := range options {
		if opt.IsEssential {
			essentialCount++
			if opt.MonthlyBudget.GreaterThan(decimal.Zero) {
				bareBonesBurn = bareBonesBurn.Add(opt.MonthlyBudget)
			}
		}
	}
	bareBonesBurn = bareBonesBurn.Round(2)

	metric := EmergencyRunwayMetric{
		EmergencyFundBalance:   efBal,
		UnallocatedLiquidCash:  unalloc,
		TotalRunwayCash:        totalRunwayCash,
		BareBonesMonthlyBurn:   bareBonesBurn,
		EssentialCategoryCount: essentialCount,
	}

	if essentialCount == 0 {
		metric.Status = RunwayStatusNeedsEssentials
		return metric
	}
	if !bareBonesBurn.GreaterThan(decimal.Zero) {
		metric.Status = RunwayStatusZeroBurn
		return metric
	}

	months := totalRunwayCash.Div(bareBonesBurn).Round(1)
	metric.Status = RunwayStatusReady
	metric.RunwayMonths = &months
	return metric
}

// ComputePulse aggregates the point-in-time balance sheet, emergency runway, and timeframe-scoped savings rate.
func ComputePulse(ctx context.Context, tx pgx.Tx, now time.Time, window TimeframeWindow) (*PulseResponse, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	acctRepo := account.NewRepo()
	accounts, err := acctRepo.ListByWorkspace(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to load accounts: %w", err)
	}

	manualItems, err := ListManualItems(ctx, tx)
	if err != nil {
		return nil, err
	}

	nwMetric, liquidMetric, debtMetric := computeBalanceSheetMetricsWithManual(accounts, manualItems)

	u := now.UTC()
	currentMonth := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	prevMonth := currentMonth.AddDate(0, -1, 0)

	priorNetWorthSnap, err := loadLatestPriorNetWorthSnapshot(ctx, tx, wsID, prevMonth)
	if err != nil {
		return nil, err
	}
	if priorNetWorthSnap != nil {
		m := priorNetWorthSnap.SnapshotMonth.UTC()
		nwMetric = applyMoMFromPriorNetWorth(nwMetric, priorNetWorthSnap.NetWorth, &m)
	} else {
		priorSnapshots, priorMonth, err := loadPriorSnapshots(ctx, tx, wsID, prevMonth)
		if err != nil {
			return nil, err
		}
		nwMetric = applyMoMComparison(nwMetric, priorSnapshots, priorMonth)
	}

	solvency, err := account.ComputeSolvencyReport(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to compute solvency report: %w", err)
	}

	excludedFundsBal, err := computeExcludedSavingsFundsBalance(ctx, tx, wsID, currentMonth)
	if err != nil {
		return nil, err
	}

	essentialOptions, err := listEssentialCategoryOptions(ctx, tx, wsID, currentMonth)
	if err != nil {
		return nil, err
	}

	runwayMetric := buildEmergencyRunwayMetric(solvency.SolvencyBuffer, solvency.TotalReservedInFunds, excludedFundsBal, essentialOptions)

	savingsMetric, err := computeTimeframeSavingsRate(ctx, tx, wsID, window.Start, window.End)
	if err != nil {
		return nil, err
	}

	return &PulseResponse{
		Timeframe:           window,
		AsOfDate:            u.Format("2006-01-02"),
		AccountCount:        len(accounts),
		ManualItemCount:     len(manualItems),
		NetWorth:            nwMetric,
		LiquidAssets:        liquidMetric,
		TotalDebt:           debtMetric,
		SavingsRate:         savingsMetric,
		EmergencyRunway:     runwayMetric,
		EssentialCategories: essentialOptions,
	}, nil
}

func loadLatestPriorNetWorthSnapshot(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, prevMonth time.Time) (*NetWorthSnapshot, error) {
	var snap NetWorthSnapshot
	err := tx.QueryRow(ctx, `
		SELECT workspace_id, snapshot_month, net_worth
		FROM net_worth_snapshots
		WHERE workspace_id = $1 AND snapshot_month <= $2::date
		ORDER BY snapshot_month DESC
		LIMIT 1
	`, wsID, prevMonth).Scan(&snap.WorkspaceID, &snap.SnapshotMonth, &snap.NetWorth)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to load prior net worth snapshot: %w", err)
	}
	return &snap, nil
}

func loadPriorSnapshots(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, prevMonth time.Time) ([]accountSnapshot, *time.Time, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT ON (account_id) account_type::text, balance, snapshot_month
		FROM account_balance_snapshots
		WHERE workspace_id = $1 AND snapshot_month <= $2::date
		ORDER BY account_id, snapshot_month DESC
	`, wsID, prevMonth)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load prior account balance snapshots: %w", err)
	}
	defer rows.Close()

	var snapshots []accountSnapshot
	var maxMonth *time.Time
	for rows.Next() {
		var rawType string
		var bal decimal.Decimal
		var snapMonth time.Time
		if err := rows.Scan(&rawType, &bal, &snapMonth); err != nil {
			return nil, nil, fmt.Errorf("failed to scan account snapshot: %w", err)
		}
		snapshots = append(snapshots, accountSnapshot{
			Type:    account.AccountType(rawType),
			Balance: bal,
		})
		m := snapMonth.UTC()
		if maxMonth == nil || m.After(*maxMonth) {
			maxMonth = &m
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("error iterating account snapshots: %w", err)
	}
	return snapshots, maxMonth, nil
}

// computeExcludedSavingsFundsBalance sums the positive balances of non-SWEEP savings
// categories the user has opted out of the emergency runway calculation via
// categories.exclude_from_runway. There is deliberately no name matching: every
// non-SWEEP category counts toward runway unless excluded.
func computeExcludedSavingsFundsBalance(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, ym time.Time) (decimal.Decimal, error) {
	nextYM := ym.AddDate(0, 1, 0)
	var hasMonthSnapshots bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1)
	`, wsID).Scan(&hasMonthSnapshots); err != nil {
		return decimal.Zero, fmt.Errorf("failed to check month metadata: %w", err)
	}

	var rows pgx.Rows
	var err error
	if hasMonthSnapshots {
		rows, err = tx.Query(ctx, `
			WITH cat_realloc AS (
				SELECT mcb.category_id,
				       COALESCE(SUM(CASE WHEN r.to_category_id = mcb.category_id THEN r.amount ELSE 0 END), 0) -
				       COALESCE(SUM(CASE WHEN r.from_category_id = mcb.category_id THEN r.amount ELSE 0 END), 0) AS net_transfer
				FROM monthly_category_budgets mcb
				INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
				LEFT JOIN budget_reallocations r
				       ON r.workspace_id = $3
				      AND r.year_month = $1::date
				      AND r.is_rollover_sweep = FALSE
				      AND (r.to_category_id = mcb.category_id OR r.from_category_id = mcb.category_id)
				WHERE mcb.workspace_id = $3
				  AND mcb.year_month = $1::date
				  AND COALESCE(mcb.rollover_mode, c.rollover_mode) <> 'SWEEP'
				GROUP BY mcb.category_id
			),
			cat_spend AS (
				SELECT t.category_id,
				       COALESCE(SUM(-t.amount), 0) AS net_spent
				FROM transactions t
				INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
				WHERE t.workspace_id = $3
				  AND t.category_id IS NOT NULL
				  AND t.is_transfer = FALSE
				  AND a.is_on_budget = TRUE
				  AND NOT EXISTS (
				      SELECT 1 FROM transactions ch
				      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
				  )
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
				GROUP BY t.category_id
			)
			SELECT COALESCE(mcb.carryover_balance, 0) +
			       mcb.original_planned +
			       COALESCE(cr.net_transfer, 0) -
			       COALESCE(cs.net_spent, 0) AS balance
			FROM monthly_category_budgets mcb
			INNER JOIN categories c
			        ON c.id = mcb.category_id
			       AND c.workspace_id = mcb.workspace_id
			LEFT JOIN cat_realloc cr ON cr.category_id = mcb.category_id
			LEFT JOIN cat_spend cs ON cs.category_id = mcb.category_id
			WHERE mcb.workspace_id = $3
			  AND mcb.year_month = $1::date
			  AND COALESCE(mcb.rollover_mode, c.rollover_mode) <> 'SWEEP'
			  AND c.exclude_from_runway = TRUE
		`, ym, nextYM, wsID)
	} else {
		rows, err = tx.Query(ctx, `
			WITH cat_realloc AS (
				SELECT c.id AS category_id,
				       COALESCE(SUM(CASE WHEN r.to_category_id = c.id THEN r.amount ELSE 0 END), 0) -
				       COALESCE(SUM(CASE WHEN r.from_category_id = c.id THEN r.amount ELSE 0 END), 0) AS net_transfer
				FROM categories c
				LEFT JOIN budget_reallocations r
				       ON r.workspace_id = $3
				      AND r.year_month = $1::date
				      AND r.is_rollover_sweep = FALSE
				      AND (r.to_category_id = c.id OR r.from_category_id = c.id)
				WHERE c.workspace_id = $3
				  AND c.rollover_mode <> 'SWEEP'
				GROUP BY c.id
			),
			cat_spend AS (
				SELECT t.category_id,
				       COALESCE(SUM(-t.amount), 0) AS net_spent
				FROM transactions t
				INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
				WHERE t.workspace_id = $3
				  AND t.category_id IS NOT NULL
				  AND t.is_transfer = FALSE
				  AND a.is_on_budget = TRUE
				  AND NOT EXISTS (
				      SELECT 1 FROM transactions ch
				      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
				  )
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
				GROUP BY t.category_id
			)
			SELECT COALESCE(mcb.carryover_balance, 0) +
			       COALESCE(mcb.original_planned, c.monthly_budget) +
			       COALESCE(cr.net_transfer, 0) -
			       COALESCE(cs.net_spent, 0) AS balance
			FROM categories c
			LEFT JOIN monthly_category_budgets mcb
			       ON mcb.workspace_id = $3
			      AND mcb.category_id = c.id
			      AND mcb.year_month = $1::date
			LEFT JOIN cat_realloc cr ON cr.category_id = c.id
			LEFT JOIN cat_spend cs ON cs.category_id = c.id
			WHERE c.workspace_id = $3
			  AND c.rollover_mode <> 'SWEEP'
			  AND c.exclude_from_runway = TRUE
		`, ym, nextYM, wsID)
	}
	if err != nil {
		return decimal.Zero, fmt.Errorf("failed to compute excluded savings funds balance: %w", err)
	}
	defer rows.Close()

	total := decimal.Zero
	for rows.Next() {
		var rawBalance decimal.Decimal
		if err := rows.Scan(&rawBalance); err != nil {
			return decimal.Zero, fmt.Errorf("failed to scan excluded savings funds balance: %w", err)
		}
		bal := rawBalance.Round(2)
		if bal.GreaterThan(decimal.Zero) {
			total = total.Add(bal)
		}
	}
	if err := rows.Err(); err != nil {
		return decimal.Zero, fmt.Errorf("error iterating excluded savings funds balances: %w", err)
	}
	return total.Round(2), nil
}

func listEssentialCategoryOptions(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, currentMonth time.Time) ([]EssentialCategoryOption, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.id,
		       COALESCE(NULLIF(mcb.name, ''), c.name) AS name,
		       COALESCE(NULLIF(mcb.group_name, ''), c.group_name) AS group_name,
		       COALESCE(mcb.original_planned, c.monthly_budget) AS monthly_budget,
		       c.is_essential,
		       COALESCE(mcb.rollover_mode, c.rollover_mode)::text AS rollover_mode,
		       c.exclude_from_runway
		FROM categories c
		LEFT JOIN monthly_category_budgets mcb
		       ON mcb.workspace_id = c.workspace_id
		      AND mcb.category_id = c.id
		      AND mcb.year_month = $2::date
		WHERE c.workspace_id = $1
		ORDER BY COALESCE(mcb.sort_order, c.sort_order) ASC,
		         COALESCE(NULLIF(mcb.group_name, ''), c.group_name) ASC,
		         COALESCE(NULLIF(mcb.name, ''), c.name) ASC
	`, wsID, currentMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load category options for runway: %w", err)
	}
	defer rows.Close()

	options := make([]EssentialCategoryOption, 0)
	for rows.Next() {
		var opt EssentialCategoryOption
		if err := rows.Scan(&opt.ID, &opt.Name, &opt.GroupName, &opt.MonthlyBudget, &opt.IsEssential, &opt.RolloverMode, &opt.ExcludeFromRunway); err != nil {
			return nil, fmt.Errorf("failed to scan category option: %w", err)
		}
		opt.MonthlyBudget = opt.MonthlyBudget.Round(2)
		options = append(options, opt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating category options: %w", err)
	}
	return options, nil
}

func computeTimeframeSavingsRate(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, startDate, endDate time.Time) (SavingsRateMetric, error) {
	startMonth := time.Date(startDate.Year(), startDate.Month(), 1, 0, 0, 0, 0, time.UTC)
	endMonth := time.Date(endDate.Year(), endDate.Month(), 1, 0, 0, 0, 0, time.UTC)

	var totalNetIncome decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(t.amount), 0)
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND a.is_on_budget = TRUE
		  AND t.is_transfer = FALSE
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
		  AND t.is_debt_credit_excluded = FALSE
		  AND (t.planned_income_id IS NOT NULL OR (t.amount > 0 AND t.category_id IS NULL))
	`, wsID, startDate, endDate).Scan(&totalNetIncome); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute total net income: %w", err)
	}

	var plannedSinking decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(mcb.original_planned), 0)
		FROM monthly_category_budgets mcb
		INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
		WHERE mcb.workspace_id = $1
		  AND mcb.year_month >= $2::date
		  AND mcb.year_month <= $3::date
		  AND COALESCE(mcb.rollover_mode, c.rollover_mode) <> 'SWEEP'
	`, wsID, startMonth, endMonth).Scan(&plannedSinking); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute sinking fund planned budgets: %w", err)
	}

	var netSinkingReallocs decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(
			CASE
				WHEN r.to_category_id IS NOT NULL
				 AND COALESCE(mcb_to.rollover_mode, c_to.rollover_mode) <> 'SWEEP'
				THEN r.amount
				ELSE 0
			END
		), 0) - COALESCE(SUM(
			CASE
				WHEN r.from_category_id IS NOT NULL
				 AND COALESCE(mcb_from.rollover_mode, c_from.rollover_mode) <> 'SWEEP'
				THEN r.amount
				ELSE 0
			END
		), 0)
		FROM budget_reallocations r
		LEFT JOIN categories c_to
		       ON c_to.id = r.to_category_id AND c_to.workspace_id = r.workspace_id
		LEFT JOIN monthly_category_budgets mcb_to
		       ON mcb_to.workspace_id = r.workspace_id
		      AND mcb_to.category_id = r.to_category_id
		      AND mcb_to.year_month = r.year_month
		LEFT JOIN categories c_from
		       ON c_from.id = r.from_category_id AND c_from.workspace_id = r.workspace_id
		LEFT JOIN monthly_category_budgets mcb_from
		       ON mcb_from.workspace_id = r.workspace_id
		      AND mcb_from.category_id = r.from_category_id
		      AND mcb_from.year_month = r.year_month
		WHERE r.workspace_id = $1
		  AND r.year_month >= $2::date
		  AND r.year_month <= $3::date
		  AND r.source_type <> 'SAVINGS_DRAW'
	`, wsID, startMonth, endMonth).Scan(&netSinkingReallocs); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute sinking fund reallocations: %w", err)
	}

	var netSinkingSpend decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(-t.amount), 0)
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		INNER JOIN categories c ON c.id = t.category_id AND c.workspace_id = t.workspace_id
		LEFT JOIN monthly_category_budgets mcb
		       ON mcb.workspace_id = t.workspace_id
		      AND mcb.category_id = t.category_id
		      AND mcb.year_month = COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date)
		WHERE t.workspace_id = $1
		  AND a.is_on_budget = TRUE
		  AND t.is_transfer = FALSE
		  AND t.category_id IS NOT NULL
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
		  AND COALESCE(mcb.rollover_mode, c.rollover_mode) <> 'SWEEP'
	`, wsID, startDate, endDate).Scan(&netSinkingSpend); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute sinking fund spending: %w", err)
	}

	netSinkingAdditions := plannedSinking.Add(netSinkingReallocs).Sub(netSinkingSpend)

	var invContributions decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(t.amount), 0)
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND a.type = 'investment'
		  AND t.is_transfer = FALSE
		  AND t.amount > 0
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
	`, wsID, startDate, endDate).Scan(&invContributions); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute investment contributions: %w", err)
	}

	var linkedDebtPaid decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(-t.amount), 0)
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND a.is_on_budget = TRUE
		  AND t.is_transfer = FALSE
		  AND t.is_debt_credit_excluded = FALSE
		  AND t.amount < 0
		  AND t.category_id IS NOT NULL
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
		  AND EXISTS (
		      SELECT 1 FROM accounts da
		      WHERE da.workspace_id = $1
		        AND da.debt_payoff_category_id = t.category_id
		        AND (
		            (da.type = 'credit_card' AND da.card_mode = 'DEBT_PAYDOWN')
		            OR da.type = 'loan'
		        )
		  )
	`, wsID, startDate, endDate).Scan(&linkedDebtPaid); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute linked debt principal paid: %w", err)
	}

	var unlinkedLoanDebtPaid decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(t.amount), 0)
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND a.type = 'loan'
		  AND a.debt_payoff_category_id IS NULL
		  AND t.is_transfer = FALSE
		  AND t.amount > 0
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
		  AND NOT EXISTS (
		      SELECT 1 FROM transactions ch
		      WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		  )
	`, wsID, startDate, endDate).Scan(&unlinkedLoanDebtPaid); err != nil {
		return SavingsRateMetric{}, fmt.Errorf("failed to compute unlinked loan principal paid: %w", err)
	}

	debtPrincipalPaid := linkedDebtPaid.Add(unlinkedLoanDebtPaid)
	return buildSavingsRateMetric(netSinkingAdditions, invContributions, debtPrincipalPaid, totalNetIncome), nil
}

// normalizeCategoryIDs rejects nil UUIDs and de-duplicates a supplied ID list.
func normalizeCategoryIDs(ids []uuid.UUID) ([]uuid.UUID, error) {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	uniqueIDs := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			return nil, ErrInvalidCategoryIDs
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	return uniqueIDs, nil
}

// UpdateEssentialCategories verifies all supplied category IDs belong to the active workspace
// and atomically updates categories.is_essential for the workspace. When
// excludedRunwayIDs is non-nil it also rewrites categories.exclude_from_runway so that
// only the supplied (non-SWEEP) savings categories remain included in emergency runway;
// when nil, existing exclusions are preserved.
func UpdateEssentialCategories(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, excludedRunwayIDs *[]uuid.UUID) ([]EssentialCategoryOption, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	uniqueIDs, err := normalizeCategoryIDs(ids)
	if err != nil {
		return nil, err
	}

	if excludedRunwayIDs != nil {
		excludedUnique, normErr := normalizeCategoryIDs(*excludedRunwayIDs)
		if normErr != nil {
			return nil, normErr
		}
		if len(excludedUnique) > 0 {
			var matchedCount int
			if err := tx.QueryRow(ctx, `
				SELECT COUNT(*)::int
				FROM categories
				WHERE workspace_id = $1 AND id = ANY($2)
			`, wsID, excludedUnique).Scan(&matchedCount); err != nil {
				return nil, fmt.Errorf("failed to verify excluded runway category ids: %w", err)
			}
			if matchedCount != len(excludedUnique) {
				return nil, ErrInvalidCategoryIDs
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE categories
			SET exclude_from_runway = (id = ANY($2))
			WHERE workspace_id = $1
		`, wsID, excludedUnique); err != nil {
			return nil, fmt.Errorf("failed to update excluded runway categories: %w", err)
		}
	}

	if len(uniqueIDs) > 0 {
		var matchedCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int
			FROM categories
			WHERE workspace_id = $1 AND id = ANY($2)
		`, wsID, uniqueIDs).Scan(&matchedCount); err != nil {
			return nil, fmt.Errorf("failed to verify essential category ids: %w", err)
		}
		if matchedCount != len(uniqueIDs) {
			return nil, ErrInvalidCategoryIDs
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE categories
		SET is_essential = (id = ANY($2))
		WHERE workspace_id = $1
	`, wsID, uniqueIDs); err != nil {
		return nil, fmt.Errorf("failed to update essential categories: %w", err)
	}

	now := time.Now().UTC()
	currentMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return listEssentialCategoryOptions(ctx, tx, wsID, currentMonth)
}
