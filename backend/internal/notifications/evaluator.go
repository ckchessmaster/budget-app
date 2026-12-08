package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/budget"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

const (
	TriggerSpendingVelocity = "SPENDING_VELOCITY"
	TriggerStatementDue     = "STATEMENT_DUE"
	TriggerSyncWarning      = "SYNC_WARNING"
	TriggerReceiptOrphaned  = "RECEIPT_ORPHANED"
	TriggerPendingUnmerged  = "PENDING_UNMERGED"
	DefaultCooldownWindow   = 24 * time.Hour
	StatementDueWindowDays  = 5
)

var SpendingVelocityThreshold = decimal.RequireFromString("0.80")

type EvaluationResult struct {
	SpendingAlertsSent        int `json:"spending_alerts_sent"`
	StatementAlertsSent       int `json:"statement_alerts_sent"`
	SyncWarningsSent          int `json:"sync_warnings_sent,omitempty"`
	PendingUnmergedAlertsSent int `json:"pending_unmerged_alerts_sent,omitempty"`
	SuppressedByCooldown      int `json:"suppressed_by_cooldown"`
}

func (r EvaluationResult) TotalSent() int {
	return r.SpendingAlertsSent + r.StatementAlertsSent + r.SyncWarningsSent + r.PendingUnmergedAlertsSent
}

type Evaluator interface {
	EvaluateWorkspace(ctx context.Context, workspaceID, userID uuid.UUID) (EvaluationResult, error)
	NotifyReceiptOrphaned(ctx context.Context, workspaceID, userID, receiptID uuid.UUID, merchantName string, totalAmount *decimal.Decimal) (bool, error)
}

type SpendingAlertCandidate struct {
	CategoryID   uuid.UUID
	CategoryName string
	TotalBudget  decimal.Decimal
	TotalSpent   decimal.Decimal
	BurnRatio    decimal.Decimal
}

type StatementAlertCandidate struct {
	AccountID        uuid.UUID
	AccountName      string
	StatementBalance decimal.Decimal
	CheckingBalance  decimal.Decimal
	DaysUntilDue     int
}

type SyncWarningCandidate struct {
	EntityID uuid.UUID
	Warning  string
}

type NotificationEvaluator struct {
	pool           *pgxpool.Pool
	push           PushService
	cooldownWindow time.Duration
	nowFn          func() time.Time
}

func NewEvaluator(pool *pgxpool.Pool, push PushService) *NotificationEvaluator {
	return &NotificationEvaluator{
		pool:           pool,
		push:           push,
		cooldownWindow: DefaultCooldownWindow,
		nowFn: func() time.Time {
			return time.Now().UTC()
		},
	}
}

func (e *NotificationEvaluator) WithClock(nowFn func() time.Time) *NotificationEvaluator {
	if nowFn != nil {
		e.nowFn = nowFn
	}
	return e
}

// ComputeBurnRatio computes spent / totalBudget and reports whether it meets or
// exceeds SpendingVelocityThreshold (0.80).
func ComputeBurnRatio(spent, totalBudget decimal.Decimal) (decimal.Decimal, bool) {
	return ComputeBurnRatioForThreshold(spent, totalBudget, 80)
}

// ComputeBurnRatioForThreshold computes spent / totalBudget and reports whether it
// meets or exceeds thresholdPct% (falling back to 80% when thresholdPct <= 0).
func ComputeBurnRatioForThreshold(spent, totalBudget decimal.Decimal, thresholdPct int) (decimal.Decimal, bool) {
	if !totalBudget.IsPositive() || !spent.IsPositive() {
		return decimal.Zero, false
	}
	threshold := SpendingVelocityThreshold
	if thresholdPct > 0 {
		threshold = decimal.NewFromInt(int64(thresholdPct)).Div(decimal.NewFromInt(100))
	}
	ratio := spent.Div(totalBudget)
	return ratio, spent.GreaterThanOrEqual(totalBudget.Mul(threshold))
}

// DaysUntilStatementDue calculates the number of days from today's UTC date until
// the next occurrence of dueDay (1..31), clamping to the last day of shorter months.
func DaysUntilStatementDue(now time.Time, dueDay int) (int, bool) {
	if dueDay < 1 || dueDay > 31 {
		return 0, false
	}

	u := now.UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)

	clampedForMonth := func(year int, month time.Month) time.Time {
		daysInMonth := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
		day := dueDay
		if day > daysInMonth {
			day = daysInMonth
		}
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}

	candidate := clampedForMonth(today.Year(), today.Month())
	if candidate.Before(today) {
		nextMonth := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
		candidate = clampedForMonth(nextMonth.Year(), nextMonth.Month())
	}

	return int(candidate.Sub(today).Hours() / 24), true
}

func EvaluateSpendingVelocityCandidates(categories []budget.CategoryBudgetView) []SpendingAlertCandidate {
	var candidates []SpendingAlertCandidate
	for _, cat := range categories {
		if !cat.BudgetAlertEnabled {
			continue
		}
		totalBudget := cat.CarryoverBalance.Add(cat.EffectiveTarget).Round(2)
		totalSpent := cat.SpentCleared.Add(cat.SpentPending).Round(2)
		ratio, exceeded := ComputeBurnRatioForThreshold(totalSpent, totalBudget, cat.BudgetAlertThresholdPct)
		if !exceeded {
			continue
		}
		candidates = append(candidates, SpendingAlertCandidate{
			CategoryID:   cat.ID,
			CategoryName: cat.Name,
			TotalBudget:  totalBudget,
			TotalSpent:   totalSpent,
			BurnRatio:    ratio,
		})
	}
	return candidates
}

func EvaluateStatementDueCandidates(accounts []account.Account, now time.Time) []StatementAlertCandidate {
	checkingBalance := decimal.Zero
	for _, a := range accounts {
		if a.Type == account.Checking && a.IsOnBudget {
			checkingBalance = checkingBalance.Add(a.CurrentBalance)
		}
	}
	checkingBalance = checkingBalance.Round(2)

	var candidates []StatementAlertCandidate
	for _, a := range accounts {
		if a.Type != account.CreditCard || !a.IsOnBudget || a.CardMode != account.PayInFull || a.StatementDueDay == nil || !a.CurrentBalance.IsNegative() {
			continue
		}
		statementBalance := a.CurrentBalance.Abs().Round(2)
		daysUntil, ok := DaysUntilStatementDue(now, *a.StatementDueDay)
		if !ok || daysUntil > StatementDueWindowDays {
			continue
		}
		if checkingBalance.LessThan(statementBalance) {
			candidates = append(candidates, StatementAlertCandidate{
				AccountID:        a.ID,
				AccountName:      a.Name,
				StatementBalance: statementBalance,
				CheckingBalance:  checkingBalance,
				DaysUntilDue:     daysUntil,
			})
		}
	}
	return candidates
}

func buildSpendingAlertPayload(c SpendingAlertCandidate) NotificationPayload {
	pct := c.BurnRatio.Mul(decimal.NewFromInt(100)).Round(0)
	return NotificationPayload{
		Title: fmt.Sprintf("Spending Alert: %s", c.CategoryName),
		Body: fmt.Sprintf(
			"You've spent $%s of $%s (%s%%) in %s this month.",
			c.TotalSpent.StringFixed(2),
			c.TotalBudget.StringFixed(2),
			pct.String(),
			c.CategoryName,
		),
		URL: "/budget",
		Tag: "spending-alert",
	}
}

func buildGroupedSpendingAlertPayload(candidates []SpendingAlertCandidate) NotificationPayload {
	if len(candidates) == 1 {
		return buildSpendingAlertPayload(candidates[0])
	}

	sorted := make([]SpendingAlertCandidate, len(candidates))
	copy(sorted, candidates)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].BurnRatio.Equal(sorted[j].BurnRatio) {
			return sorted[i].BurnRatio.GreaterThan(sorted[j].BurnRatio)
		}
		return sorted[i].CategoryName < sorted[j].CategoryName
	})

	const maxListed = 3
	limit := len(sorted)
	if limit > maxListed {
		limit = maxListed
	}
	parts := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		pct := sorted[i].BurnRatio.Mul(decimal.NewFromInt(100)).Round(0)
		parts = append(parts, fmt.Sprintf("%s (%s%%)", sorted[i].CategoryName, pct.String()))
	}

	var summary string
	if len(sorted) > maxListed {
		summary = fmt.Sprintf("%s, and %d more", strings.Join(parts, ", "), len(sorted)-maxListed)
	} else {
		summary = strings.Join(parts, ", ")
	}

	return NotificationPayload{
		Title: fmt.Sprintf("Spending Alert: %d Categories", len(sorted)),
		Body:  fmt.Sprintf("%s have reached their budget alert thresholds.", summary),
		URL:   "/budget",
		Tag:   "spending-alert",
	}
}

func buildStatementAlertPayload(c StatementAlertCandidate) NotificationPayload {
	duePhrase := fmt.Sprintf("due in %d days", c.DaysUntilDue)
	switch c.DaysUntilDue {
	case 0:
		duePhrase = "due today"
	case 1:
		duePhrase = "due in 1 day"
	}
	return NotificationPayload{
		Title: fmt.Sprintf("Statement Due Soon: %s", c.AccountName),
		Body: fmt.Sprintf(
			"%s statement ($%s) is %s, exceeding checking balance ($%s).",
			c.AccountName,
			c.StatementBalance.StringFixed(2),
			duePhrase,
			c.CheckingBalance.StringFixed(2),
		),
		URL: "/accounts",
		Tag: fmt.Sprintf("statement-due-%s", c.AccountID),
	}
}

// EvaluateSyncWarningCandidates deduplicates raw SimpleFIN sync warnings and assigns each
// a deterministic cooldown entity ID scoped to the workspace.
func EvaluateSyncWarningCandidates(workspaceID uuid.UUID, warnings []string) []SyncWarningCandidate {
	if workspaceID == uuid.Nil || len(warnings) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(warnings))
	var candidates []SyncWarningCandidate
	for _, raw := range warnings {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		candidates = append(candidates, SyncWarningCandidate{
			EntityID: uuid.NewSHA1(workspaceID, []byte("sync-warning:"+key)),
			Warning:  trimmed,
		})
	}
	return candidates
}

func buildSyncWarningPayload(c SyncWarningCandidate) NotificationPayload {
	lower := strings.ToLower(c.Warning)
	var instruction string
	switch {
	case strings.Contains(lower, "auth") ||
		strings.Contains(lower, "credential") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "login") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "attention"):
		instruction = "Open Settings → Bank Connection, then sign in to SimpleFIN Bridge to re-authenticate your bank (or reconnect with a new setup token)."
	case strings.Contains(lower, "rate") || strings.Contains(lower, "limit") || strings.Contains(lower, "429"):
		instruction = "SimpleFIN is temporarily rate-limited. Wait a few minutes, then open Settings → Bank Connection and tap Sync Now."
	default:
		instruction = "Open Settings → Bank Connection to review your SimpleFIN Bridge connection and tap Sync Now to retry."
	}

	warningText := strings.TrimRight(c.Warning, ". ")
	return NotificationPayload{
		Title: "Bank Sync Warning",
		Body:  fmt.Sprintf("%s. %s", warningText, instruction),
		URL:   "/settings#bank",
		Tag:   "sync-warning",
	}
}

// pendingUnmergedAlertRow is one undismissed, unnotified pending_unmerged_alerts row as the
// evaluator needs it: enough to summarize counts and name the merchants involved.
type pendingUnmergedAlertRow struct {
	ID           uuid.UUID
	Kind         string
	MerchantName string
}

func pluralNoun(n int) string {
	if n == 1 {
		return "transaction"
	}
	return "transactions"
}

func wasWere(n int) string {
	if n == 1 {
		return "was"
	}
	return "were"
}

// BuildPendingUnmergedPayload constructs the grouped W3C Web Push payload summarizing pending
// transactions that were dropped or automatically removed without merging into a posted row.
func BuildPendingUnmergedPayload(droppedCount, prunedCount int, topMerchants []string) NotificationPayload {
	var body string
	switch {
	case droppedCount > 0 && prunedCount > 0:
		body = fmt.Sprintf("%d dropped and %d removed pending transactions did not merge automatically.", droppedCount, prunedCount)
	case droppedCount > 0:
		body = fmt.Sprintf("%d dropped pending %s did not merge automatically.", droppedCount, pluralNoun(droppedCount))
	default:
		body = fmt.Sprintf("%d pending %s %s automatically removed without merging.", prunedCount, pluralNoun(prunedCount), wasWere(prunedCount))
	}

	if len(topMerchants) > 0 {
		const maxListed = 3
		limit := len(topMerchants)
		if limit > maxListed {
			limit = maxListed
		}
		body += " Review: " + strings.Join(topMerchants[:limit], ", ")
		if len(topMerchants) > maxListed {
			body += fmt.Sprintf(", and %d more", len(topMerchants)-maxListed)
		}
	}

	return NotificationPayload{
		Title: "Pending Transactions Need Review",
		Body:  body,
		URL:   "/budget?panel=transactions&filter=dropped",
		Tag:   "pending-unmerged",
	}
}

// summarizePendingAlerts counts dropped vs pruned alerts and collects distinct merchant names
// (most recent first) for the grouped push body.
func summarizePendingAlerts(rows []pendingUnmergedAlertRow) (dropped, pruned int, topMerchants []string) {
	seen := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		switch r.Kind {
		case "DROPPED":
			dropped++
		case "PRUNED":
			pruned++
		}
		name := strings.TrimSpace(r.MerchantName)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		topMerchants = append(topMerchants, name)
	}
	return dropped, pruned, topMerchants
}

type claimedCooldown struct {
	triggerType string
	entityID    uuid.UUID
	prevSentAt  *time.Time
}

func (e *NotificationEvaluator) sendToRecipients(
	ctx context.Context,
	workspaceID, userID uuid.UUID,
	recipients []uuid.UUID,
	payload NotificationPayload,
	now time.Time,
	claims []claimedCooldown,
) (sent bool, errs []error) {
	succeededCount := 0
	for _, recipientID := range recipients {
		if err := e.push.SendNotification(ctx, recipientID, payload); err != nil {
			errs = append(errs, err)
		} else {
			succeededCount++
		}
	}

	if succeededCount == 0 && len(errs) > 0 {
		for _, c := range claims {
			if relErr := e.releaseCooldown(ctx, workspaceID, userID, c.triggerType, c.entityID, now, c.prevSentAt); relErr != nil {
				errs = append(errs, relErr)
			}
		}
		return false, errs
	}

	return succeededCount > 0, errs
}

func (e *NotificationEvaluator) EvaluateWorkspace(ctx context.Context, workspaceID, userID uuid.UUID) (EvaluationResult, error) {
	if e == nil || e.pool == nil || e.push == nil || !e.push.Enabled() || userID == uuid.Nil {
		return EvaluationResult{}, nil
	}
	if workspaceID != uuid.Nil {
		ctx = db.WithWorkspaceID(ctx, workspaceID)
	}

	now := e.nowFn().UTC()
	ym := budget.NormalizeYearMonth(now)
	nextYM := ym.AddDate(0, 1, 0)

	var (
		categories    []budget.CategoryBudgetView
		accounts      []account.Account
		syncWarnings  []string
		pendingAlerts []pendingUnmergedAlertRow
		recipients    []uuid.UUID
		visible       bool
	)

	err := db.WithWorkspaceTx(ctx, e.pool, userID, func(tx pgx.Tx) error {
		if workspaceID == uuid.Nil {
			resolved, err := db.ActiveWorkspaceID(ctx, tx)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
			workspaceID = resolved
			visible = true
		} else {
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)
			`, workspaceID).Scan(&visible); err != nil {
				return err
			}
			if !visible {
				return nil
			}
		}

		var hasMonthSnapshots bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1)
		`, workspaceID).Scan(&hasMonthSnapshots); err != nil {
			return fmt.Errorf("failed to check month metadata for notifications: %w", err)
		}

		var catRows pgx.Rows
		var err error
		if hasMonthSnapshots {
			catRows, err = tx.Query(ctx, `
				WITH cat_realloc AS (
					SELECT mcb.category_id,
					       COALESCE(SUM(CASE WHEN r.to_category_id = mcb.category_id THEN r.amount ELSE 0 END), 0) -
					       COALESCE(SUM(CASE WHEN r.from_category_id = mcb.category_id THEN r.amount ELSE 0 END), 0) AS net_transfer
					FROM monthly_category_budgets mcb
					LEFT JOIN budget_reallocations r
					       ON r.workspace_id = $3
					      AND r.year_month = $1::date
					      AND r.is_rollover_sweep = FALSE
					      AND (r.to_category_id = mcb.category_id OR r.from_category_id = mcb.category_id)
					WHERE mcb.workspace_id = $3 AND mcb.year_month = $1::date
					GROUP BY mcb.category_id
				),
				cat_spend AS (
					SELECT t.category_id,
					       COALESCE(SUM(CASE WHEN t.status = 'POSTED' THEN -t.amount ELSE 0 END), 0) AS spent_cleared,
					       COALESCE(SUM(CASE WHEN t.status = 'PENDING' THEN -t.amount ELSE 0 END), 0) AS spent_pending
					FROM transactions t
					INNER JOIN accounts a ON a.id = t.account_id
					WHERE t.workspace_id = $3
					  AND a.workspace_id = $3
					  AND t.category_id IS NOT NULL
					  AND t.is_transfer = FALSE
					  AND a.is_on_budget = TRUE
					  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
					  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
					GROUP BY t.category_id
				)
				SELECT c.id,
				       COALESCE(NULLIF(mcb.name, ''), c.name) AS name,
				       COALESCE(mcb.budget_alert_enabled, c.budget_alert_enabled) AS budget_alert_enabled,
				       COALESCE(mcb.budget_alert_threshold_pct, c.budget_alert_threshold_pct) AS budget_alert_threshold_pct,
				       mcb.original_planned,
				       COALESCE(mcb.carryover_balance, 0) AS carryover_balance,
				       COALESCE(cr.net_transfer, 0) AS net_transfer,
				       COALESCE(cs.spent_cleared, 0) AS spent_cleared,
				       COALESCE(cs.spent_pending, 0) AS spent_pending
				FROM monthly_category_budgets mcb
				INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
				LEFT JOIN cat_realloc cr ON cr.category_id = mcb.category_id
				LEFT JOIN cat_spend cs ON cs.category_id = mcb.category_id
				WHERE mcb.workspace_id = $3 AND mcb.year_month = $1::date
				ORDER BY COALESCE(mcb.sort_order, c.sort_order) ASC,
				         COALESCE(NULLIF(mcb.name, ''), c.name) ASC
			`, ym, nextYM, workspaceID)
		} else {
			catRows, err = tx.Query(ctx, `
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
					GROUP BY c.id
				),
				cat_spend AS (
					SELECT t.category_id,
					       COALESCE(SUM(CASE WHEN t.status = 'POSTED' THEN -t.amount ELSE 0 END), 0) AS spent_cleared,
					       COALESCE(SUM(CASE WHEN t.status = 'PENDING' THEN -t.amount ELSE 0 END), 0) AS spent_pending
					FROM transactions t
					INNER JOIN accounts a ON a.id = t.account_id
					WHERE t.workspace_id = $3
					  AND a.workspace_id = $3
					  AND t.category_id IS NOT NULL
					  AND t.is_transfer = FALSE
					  AND a.is_on_budget = TRUE
					  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
					  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
					GROUP BY t.category_id
				)
				SELECT c.id,
				       c.name,
				       c.budget_alert_enabled,
				       c.budget_alert_threshold_pct,
				       COALESCE(mcb.original_planned, c.monthly_budget) AS original_planned,
				       COALESCE(mcb.carryover_balance, 0) AS carryover_balance,
				       COALESCE(cr.net_transfer, 0) AS net_transfer,
				       COALESCE(cs.spent_cleared, 0) AS spent_cleared,
				       COALESCE(cs.spent_pending, 0) AS spent_pending
				FROM categories c
				LEFT JOIN monthly_category_budgets mcb
				       ON mcb.workspace_id = $3
				      AND mcb.category_id = c.id
				      AND mcb.year_month = $1::date
				LEFT JOIN cat_realloc cr ON cr.category_id = c.id
				LEFT JOIN cat_spend cs ON cs.category_id = c.id
				WHERE c.workspace_id = $3
				ORDER BY c.sort_order ASC, c.name ASC
			`, ym, nextYM, workspaceID)
		}
		if err != nil {
			return fmt.Errorf("failed to load category budgets for notification evaluation: %w", err)
		}
		defer catRows.Close()

		for catRows.Next() {
			var v budget.CategoryBudgetView
			var netTransfer decimal.Decimal
			if err := catRows.Scan(
				&v.ID,
				&v.Name,
				&v.BudgetAlertEnabled,
				&v.BudgetAlertThresholdPct,
				&v.OriginalPlanned,
				&v.CarryoverBalance,
				&netTransfer,
				&v.SpentCleared,
				&v.SpentPending,
			); err != nil {
				return fmt.Errorf("failed to scan category budget row: %w", err)
			}
			v.CarryoverBalance = v.CarryoverBalance.Round(2)
			v.EffectiveTarget = v.OriginalPlanned.Add(netTransfer).Round(2)
			categories = append(categories, v)
		}
		if err := catRows.Err(); err != nil {
			return fmt.Errorf("error iterating category budget rows: %w", err)
		}

		acctRows, err := tx.Query(ctx, `
			SELECT id, workspace_id, name, type, current_balance, is_on_budget, card_mode, statement_due_day
			FROM accounts
			WHERE workspace_id = $1
			ORDER BY type ASC, name ASC
		`, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to load accounts for notification evaluation: %w", err)
		}
		defer acctRows.Close()

		for acctRows.Next() {
			var a account.Account
			var accType, cardMode string
			if err := acctRows.Scan(
				&a.ID,
				&a.WorkspaceID,
				&a.Name,
				&accType,
				&a.CurrentBalance,
				&a.IsOnBudget,
				&cardMode,
				&a.StatementDueDay,
			); err != nil {
				return fmt.Errorf("failed to scan account row: %w", err)
			}
			a.Type = account.AccountType(accType)
			a.CardMode = account.CCMode(cardMode)
			accounts = append(accounts, a)
		}
		if err := acctRows.Err(); err != nil {
			return fmt.Errorf("error iterating account rows: %w", err)
		}

		var rawWarningsJSON []byte
		warnErr := tx.QueryRow(ctx, `
			SELECT COALESCE(last_sync_warnings, '[]'::jsonb)
			FROM simplefin_connections
			WHERE workspace_id = $1
			LIMIT 1
		`, workspaceID).Scan(&rawWarningsJSON)
		if warnErr != nil && !errors.Is(warnErr, pgx.ErrNoRows) {
			return fmt.Errorf("failed to load sync warnings for notification evaluation: %w", warnErr)
		}
		if len(rawWarningsJSON) > 0 {
			_ = json.Unmarshal(rawWarningsJSON, &syncWarnings)
		}

		alertRows, err := tx.Query(ctx, `
			SELECT id, kind, merchant_name
			FROM pending_unmerged_alerts
			WHERE workspace_id = $1 AND dismissed_at IS NULL AND notified_at IS NULL
			ORDER BY created_at DESC
		`, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to load pending unmerged alerts for notification evaluation: %w", err)
		}
		for alertRows.Next() {
			var row pendingUnmergedAlertRow
			if err := alertRows.Scan(&row.ID, &row.Kind, &row.MerchantName); err != nil {
				alertRows.Close()
				return fmt.Errorf("failed to scan pending unmerged alert row: %w", err)
			}
			pendingAlerts = append(pendingAlerts, row)
		}
		if err := alertRows.Err(); err != nil {
			alertRows.Close()
			return fmt.Errorf("error iterating pending unmerged alert rows: %w", err)
		}
		alertRows.Close()

		memberRows, err := tx.Query(ctx, `
			SELECT user_id
			FROM workspace_members
			WHERE workspace_id = $1
			ORDER BY created_at ASC
		`, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to load workspace recipients: %w", err)
		}
		defer memberRows.Close()

		for memberRows.Next() {
			var memberID uuid.UUID
			if err := memberRows.Scan(&memberID); err != nil {
				return fmt.Errorf("failed to scan workspace recipient: %w", err)
			}
			recipients = append(recipients, memberID)
		}
		if err := memberRows.Err(); err != nil {
			return fmt.Errorf("error iterating workspace recipients: %w", err)
		}

		return nil
	})
	if err != nil {
		return EvaluationResult{}, err
	}
	if !visible || workspaceID == uuid.Nil {
		return EvaluationResult{}, nil
	}
	if len(recipients) == 0 {
		recipients = []uuid.UUID{userID}
	}

	var result EvaluationResult
	var allErrs []error

	var activeSpending []SpendingAlertCandidate
	var spendingClaims []claimedCooldown
	for _, cand := range EvaluateSpendingVelocityCandidates(categories) {
		claimed, prevSentAt, err := e.claimCooldown(ctx, workspaceID, userID, TriggerSpendingVelocity, cand.CategoryID, now)
		if err != nil {
			allErrs = append(allErrs, err)
			continue
		}
		if !claimed {
			result.SuppressedByCooldown++
			continue
		}
		activeSpending = append(activeSpending, cand)
		spendingClaims = append(spendingClaims, claimedCooldown{
			triggerType: TriggerSpendingVelocity,
			entityID:    cand.CategoryID,
			prevSentAt:  prevSentAt,
		})
	}

	if len(activeSpending) > 0 {
		payload := buildGroupedSpendingAlertPayload(activeSpending)
		sent, sendErrs := e.sendToRecipients(ctx, workspaceID, userID, recipients, payload, now, spendingClaims)
		if sent {
			result.SpendingAlertsSent++
		}
		allErrs = append(allErrs, sendErrs...)
	}

	type queuedAlert struct {
		triggerType string
		entityID    uuid.UUID
		payload     NotificationPayload
	}
	var queue []queuedAlert
	for _, cand := range EvaluateStatementDueCandidates(accounts, now) {
		queue = append(queue, queuedAlert{
			triggerType: TriggerStatementDue,
			entityID:    cand.AccountID,
			payload:     buildStatementAlertPayload(cand),
		})
	}
	for _, cand := range EvaluateSyncWarningCandidates(workspaceID, syncWarnings) {
		queue = append(queue, queuedAlert{
			triggerType: TriggerSyncWarning,
			entityID:    cand.EntityID,
			payload:     buildSyncWarningPayload(cand),
		})
	}

	for _, item := range queue {
		claimed, prevSentAt, err := e.claimCooldown(ctx, workspaceID, userID, item.triggerType, item.entityID, now)
		if err != nil {
			allErrs = append(allErrs, err)
			continue
		}
		if !claimed {
			result.SuppressedByCooldown++
			continue
		}

		sent, sendErrs := e.sendToRecipients(
			ctx,
			workspaceID,
			userID,
			recipients,
			item.payload,
			now,
			[]claimedCooldown{{
				triggerType: item.triggerType,
				entityID:    item.entityID,
				prevSentAt:  prevSentAt,
			}},
		)
		if sent {
			switch item.triggerType {
			case TriggerStatementDue:
				result.StatementAlertsSent++
			case TriggerSyncWarning:
				result.SyncWarningsSent++
			}
		}
		allErrs = append(allErrs, sendErrs...)
	}

	// Pending unmerged alerts are summarized into a single grouped push per 24h window, keyed
	// on the workspace so a burst of drops/removes produces one notification, not one per row.
	if len(pendingAlerts) > 0 {
		claimed, prevSentAt, err := e.claimCooldown(ctx, workspaceID, userID, TriggerPendingUnmerged, workspaceID, now)
		if err != nil {
			allErrs = append(allErrs, err)
		} else if !claimed {
			result.SuppressedByCooldown++
		} else {
			dropped, pruned, topMerchants := summarizePendingAlerts(pendingAlerts)
			payload := BuildPendingUnmergedPayload(dropped, pruned, topMerchants)
			sent, sendErrs := e.sendToRecipients(
				ctx,
				workspaceID,
				userID,
				recipients,
				payload,
				now,
				[]claimedCooldown{{
					triggerType: TriggerPendingUnmerged,
					entityID:    workspaceID,
					prevSentAt:  prevSentAt,
				}},
			)
			if sent {
				result.PendingUnmergedAlertsSent++
				ids := make([]uuid.UUID, 0, len(pendingAlerts))
				for _, row := range pendingAlerts {
					ids = append(ids, row.ID)
				}
				if markErr := e.markPendingAlertsNotified(ctx, workspaceID, userID, ids, now); markErr != nil {
					allErrs = append(allErrs, markErr)
				}
			}
			allErrs = append(allErrs, sendErrs...)
		}
	}

	return result, errors.Join(allErrs...)
}

// markPendingAlertsNotified stamps notified_at on the alert rows included in a successful push
// so they are not re-summarized on the next evaluation.
func (e *NotificationEvaluator) markPendingAlertsNotified(
	ctx context.Context,
	workspaceID, userID uuid.UUID,
	ids []uuid.UUID,
	now time.Time,
) error {
	if len(ids) == 0 {
		return nil
	}
	return db.WithWorkspaceTx(ctx, e.pool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE pending_unmerged_alerts
			SET notified_at = $2
			WHERE workspace_id = $1 AND id = ANY($3) AND notified_at IS NULL
		`, workspaceID, now, ids)
		return err
	})
}

// BuildReceiptOrphanedPayload constructs the W3C Web Push payload for an orphaned receipt.
func BuildReceiptOrphanedPayload(receiptID uuid.UUID, merchantName string, totalAmount *decimal.Decimal) NotificationPayload {
	label := strings.TrimSpace(merchantName)
	if label == "" {
		label = "A receipt"
	}
	if totalAmount != nil && totalAmount.IsPositive() {
		label = fmt.Sprintf("%s ($%s)", label, totalAmount.StringFixed(2))
	}
	return NotificationPayload{
		Title: "Unmatched receipt needs review",
		Body:  fmt.Sprintf("%s could not be matched to a bank charge after 7 days.", label),
		URL:   fmt.Sprintf("/receipts?highlight=%s", receiptID.String()),
		Tag:   fmt.Sprintf("receipt-orphaned-%s", receiptID.String()),
	}
}

// NotifyReceiptOrphaned sends an RLS-scoped Web Push alert (with 24h cooldown) when
// a receipt times out to ORPHANED without matching a bank transaction.
func (e *NotificationEvaluator) NotifyReceiptOrphaned(
	ctx context.Context,
	workspaceID, userID, receiptID uuid.UUID,
	merchantName string,
	totalAmount *decimal.Decimal,
) (bool, error) {
	if e == nil || e.pool == nil || e.push == nil || !e.push.Enabled() || userID == uuid.Nil || workspaceID == uuid.Nil {
		return false, nil
	}
	ctx = db.WithWorkspaceID(ctx, workspaceID)

	var visible bool
	var recipients []uuid.UUID
	err := db.WithWorkspaceTx(ctx, e.pool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)`, workspaceID).Scan(&visible); err != nil {
			return err
		}
		if !visible {
			return nil
		}
		rows, err := tx.Query(ctx, `
			SELECT user_id
			FROM workspace_members
			WHERE workspace_id = $1
			ORDER BY created_at ASC
		`, workspaceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var memberID uuid.UUID
			if err := rows.Scan(&memberID); err != nil {
				return err
			}
			recipients = append(recipients, memberID)
		}
		return rows.Err()
	})
	if err != nil {
		return false, err
	}
	if !visible {
		return false, nil
	}
	if len(recipients) == 0 {
		recipients = []uuid.UUID{userID}
	}

	now := e.nowFn().UTC()
	claimed, prevSentAt, err := e.claimCooldown(ctx, workspaceID, userID, TriggerReceiptOrphaned, receiptID, now)
	if err != nil || !claimed {
		return false, err
	}

	payload := BuildReceiptOrphanedPayload(receiptID, merchantName, totalAmount)
	sent, sendErrs := e.sendToRecipients(
		ctx,
		workspaceID,
		userID,
		recipients,
		payload,
		now,
		[]claimedCooldown{{
			triggerType: TriggerReceiptOrphaned,
			entityID:    receiptID,
			prevSentAt:  prevSentAt,
		}},
	)
	return sent, errors.Join(sendErrs...)
}

func (e *NotificationEvaluator) claimCooldown(
	ctx context.Context,
	workspaceID, userID uuid.UUID,
	triggerType string,
	entityID uuid.UUID,
	now time.Time,
) (claimed bool, prevSentAt *time.Time, err error) {
	cutoff := now.Add(-e.cooldownWindow)

	err = db.WithWorkspaceTx(ctx, e.pool, userID, func(tx pgx.Tx) error {
		var existingSentAt time.Time
		scanErr := tx.QueryRow(ctx, `
			SELECT last_sent_at
			FROM notification_cooldowns
			WHERE workspace_id = $1 AND trigger_type = $2 AND entity_id = $3
			FOR UPDATE
		`, workspaceID, triggerType, entityID).Scan(&existingSentAt)
		if scanErr == nil {
			if existingSentAt.After(cutoff) {
				claimed = false
				return nil
			}
			if _, updErr := tx.Exec(ctx, `
				UPDATE notification_cooldowns
				SET last_sent_at = $4
				WHERE workspace_id = $1 AND trigger_type = $2 AND entity_id = $3
			`, workspaceID, triggerType, entityID, now); updErr != nil {
				return updErr
			}
			prevCopy := existingSentAt
			prevSentAt = &prevCopy
			claimed = true
			return nil
		}
		if !errors.Is(scanErr, pgx.ErrNoRows) {
			return scanErr
		}

		var insertedID uuid.UUID
		insErr := tx.QueryRow(ctx, `
			INSERT INTO notification_cooldowns (workspace_id, trigger_type, entity_id, last_sent_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (workspace_id, trigger_type, entity_id) DO UPDATE
			SET last_sent_at = EXCLUDED.last_sent_at
			WHERE notification_cooldowns.last_sent_at <= $5
			RETURNING id
		`, workspaceID, triggerType, entityID, now, cutoff).Scan(&insertedID)
		if insErr != nil {
			if errors.Is(insErr, pgx.ErrNoRows) {
				claimed = false
				return nil
			}
			return insErr
		}

		claimed = true
		return nil
	})
	return claimed, prevSentAt, err
}

func (e *NotificationEvaluator) releaseCooldown(
	ctx context.Context,
	workspaceID, userID uuid.UUID,
	triggerType string,
	entityID uuid.UUID,
	claimedAt time.Time,
	prevSentAt *time.Time,
) error {
	return db.WithWorkspaceTx(ctx, e.pool, userID, func(tx pgx.Tx) error {
		if prevSentAt == nil {
			_, err := tx.Exec(ctx, `
				DELETE FROM notification_cooldowns
				WHERE workspace_id = $1 AND trigger_type = $2 AND entity_id = $3 AND last_sent_at = $4
			`, workspaceID, triggerType, entityID, claimedAt)
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE notification_cooldowns
			SET last_sent_at = $5
			WHERE workspace_id = $1 AND trigger_type = $2 AND entity_id = $3 AND last_sent_at = $4
		`, workspaceID, triggerType, entityID, claimedAt, *prevSentAt)
		return err
	})
}
