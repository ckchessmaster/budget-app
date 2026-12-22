package categorization

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func normalizeRuleFields(
	matchType, pattern string,
	mccCodes *string,
	direction string,
	minAmt, maxAmt *decimal.Decimal,
	catID *uuid.UUID,
	incomeName *string,
	markAsTransfer bool,
	renameMerchant *string,
) (Rule, error) {
	pat := strings.TrimSpace(pattern)
	normMCC, err := NormalizeMCCCodes(mccCodes)
	if err != nil {
		return Rule{}, fmt.Errorf("%w: mcc_codes must be comma-separated 4-digit codes", ErrInvalidRule)
	}
	if pat == "" && normMCC == nil {
		return Rule{}, fmt.Errorf("%w: merchant_pattern or mcc_codes is required", ErrInvalidRule)
	}

	mt := strings.ToUpper(strings.TrimSpace(matchType))
	if mt == "" {
		mt = MatchTypeContains
	}
	if !IsValidMatchType(mt) {
		return Rule{}, fmt.Errorf("%w: invalid match_type", ErrInvalidRule)
	}
	if pat != "" && mt == MatchTypeRegex {
		if _, err := regexp.Compile("(?i)" + pat); err != nil {
			return Rule{}, fmt.Errorf("%w: invalid regex pattern", ErrInvalidRule)
		}
	}

	dir := strings.ToUpper(strings.TrimSpace(direction))
	if dir == "" {
		dir = DirectionAny
	}
	if dir != DirectionAny && dir != DirectionExpense && dir != DirectionInflow {
		return Rule{}, fmt.Errorf("%w: invalid direction", ErrInvalidRule)
	}

	var normMin, normMax *decimal.Decimal
	if minAmt != nil {
		v := minAmt.Abs().Round(2)
		normMin = &v
	}
	if maxAmt != nil {
		v := maxAmt.Abs().Round(2)
		normMax = &v
	}
	if normMin != nil && normMax != nil && normMin.GreaterThan(*normMax) {
		return Rule{}, fmt.Errorf("%w: min_amount cannot exceed max_amount", ErrInvalidRule)
	}

	var cleanCatID *uuid.UUID
	if catID != nil && *catID != uuid.Nil {
		id := *catID
		cleanCatID = &id
	}

	var cleanIncome *string
	if incomeName != nil {
		trimmed := strings.TrimSpace(*incomeName)
		if trimmed != "" {
			cleanIncome = &trimmed
		}
	}

	hasCat := cleanCatID != nil
	hasInc := cleanIncome != nil
	targetCount := 0
	if hasCat {
		targetCount++
	}
	if hasInc {
		targetCount++
	}
	if markAsTransfer {
		targetCount++
	}
	if targetCount != 1 {
		return Rule{}, fmt.Errorf("%w: exactly one of category_id, planned_income_name, or mark_as_transfer is required", ErrInvalidRule)
	}

	var cleanRename *string
	if renameMerchant != nil {
		trimmed := strings.TrimSpace(*renameMerchant)
		if trimmed != "" {
			cleanRename = &trimmed
		}
	}

	return Rule{
		MatchType:         mt,
		MerchantPattern:   pat,
		MCCCodes:          normMCC,
		Direction:         dir,
		MinAmount:         normMin,
		MaxAmount:         normMax,
		CategoryID:        cleanCatID,
		PlannedIncomeName: cleanIncome,
		MarkAsTransfer:    markAsTransfer,
		RenameMerchant:    cleanRename,
	}, nil
}

func loadActiveCategoriesForMonth(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, ym time.Time) (map[uuid.UUID]string, error) {
	normYM := time.Date(ym.UTC().Year(), ym.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)

	var hasMonth bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1 AND year_month = $2::date)
		    OR EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1 AND year_month = $2::date)
	`, wsID, normYM).Scan(&hasMonth); err != nil {
		return nil, err
	}

	sourceYM := normYM
	useFallbackCategories := false
	if !hasMonth {
		var prevYM time.Time
		err := tx.QueryRow(ctx, `
			SELECT year_month
			FROM monthly_budget_metadata
			WHERE workspace_id = $1 AND year_month < $2::date
			ORDER BY year_month DESC
			LIMIT 1
		`, wsID, normYM).Scan(&prevYM)
		if err == nil {
			sourceYM = prevYM
		} else if errors.Is(err, pgx.ErrNoRows) {
			var anyMeta bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1)
				    OR EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1)
			`, wsID).Scan(&anyMeta); err != nil {
				return nil, err
			}
			if anyMeta {
				return map[uuid.UUID]string{}, nil
			}
			useFallbackCategories = true
		} else {
			return nil, err
		}
	}

	out := make(map[uuid.UUID]string)
	var rows pgx.Rows
	var qErr error
	if useFallbackCategories {
		rows, qErr = tx.Query(ctx, `
			SELECT id, name FROM categories WHERE workspace_id = $1
		`, wsID)
	} else {
		rows, qErr = tx.Query(ctx, `
			SELECT mcb.category_id, COALESCE(NULLIF(mcb.name, ''), c.name)
			FROM monthly_category_budgets mcb
			INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
			WHERE mcb.workspace_id = $1 AND mcb.year_month = $2::date
		`, wsID, sourceYM)
	}
	if qErr != nil {
		return nil, qErr
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func resolveCategoryDisplayName(ctx context.Context, tx pgx.Tx, wsID, catID uuid.UUID) (*string, error) {
	now := time.Now().UTC()
	currentYM := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	active, err := loadActiveCategoriesForMonth(ctx, tx, wsID, currentYM)
	if err != nil {
		return nil, err
	}
	if name, ok := active[catID]; ok && strings.TrimSpace(name) != "" {
		return &name, nil
	}
	var name string
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(
			(SELECT COALESCE(NULLIF(mcb.name, ''), c.name)
			 FROM monthly_category_budgets mcb
			 INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
			 WHERE mcb.workspace_id = $1 AND mcb.category_id = $2
			 ORDER BY mcb.year_month DESC LIMIT 1),
			(SELECT name FROM categories WHERE id = $2 AND workspace_id = $1)
		)
	`, wsID, catID).Scan(&name)
	if err == nil && strings.TrimSpace(name) != "" {
		return &name, nil
	}
	return nil, nil
}

func enrichRuleStatuses(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, rules []Rule) error {
	if len(rules) == 0 {
		return nil
	}
	now := time.Now().UTC()
	currentYM := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	activeCats, err := loadActiveCategoriesForMonth(ctx, tx, wsID, currentYM)
	if err != nil {
		return err
	}

	incRows, err := tx.Query(ctx, `
		SELECT LOWER(TRIM(name))
		FROM monthly_planned_incomes
		WHERE workspace_id = $1 AND year_month = $2::date
	`, wsID, currentYM)
	if err != nil {
		return err
	}
	activeIncomes := make(map[string]struct{})
	for incRows.Next() {
		var nameLower string
		if err := incRows.Scan(&nameLower); err != nil {
			incRows.Close()
			return err
		}
		activeIncomes[nameLower] = struct{}{}
	}
	incRows.Close()
	if err := incRows.Err(); err != nil {
		return err
	}

	for i := range rules {
		r := &rules[i]
		if r.MarkAsTransfer {
			r.IsOrphaned = false
			r.OrphanReason = ""
			continue
		}
		if r.PlannedIncomeName != nil && strings.TrimSpace(*r.PlannedIncomeName) != "" {
			if _, ok := activeIncomes[strings.ToLower(strings.TrimSpace(*r.PlannedIncomeName))]; !ok {
				r.IsOrphaned = true
				r.OrphanReason = fmt.Sprintf("Planned income %q is not in the current month's budget", *r.PlannedIncomeName)
			}
			continue
		}
		if r.CategoryID == nil {
			r.IsOrphaned = true
			r.OrphanReason = "Target category was deleted"
			continue
		}
		if liveName, ok := activeCats[*r.CategoryID]; ok {
			nameCopy := liveName
			r.TargetCategoryName = &nameCopy
			r.IsOrphaned = false
			r.OrphanReason = ""
		} else {
			r.IsOrphaned = true
			r.OrphanReason = "Target category is not in the current month's budget"
		}
	}
	return nil
}

func CountOrphanedRules(ctx context.Context, tx pgx.Tx) (int, error) {
	rules, err := ListRules(ctx, tx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, r := range rules {
		if r.IsOrphaned {
			count++
		}
	}
	return count, nil
}

func ListRules(ctx context.Context, tx pgx.Tx) ([]Rule, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, workspace_id, priority, match_type, COALESCE(merchant_pattern, ''), mcc_codes, account_id,
		       direction, min_amount, max_amount, category_id, target_category_name, planned_income_name,
		       mark_as_transfer, rename_merchant, require_review, is_active, created_at, updated_at
		FROM categorization_rules
		WHERE workspace_id = $1
		ORDER BY priority ASC, created_at ASC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rules []Rule
	for rows.Next() {
		var r Rule
		if err := rows.Scan(
			&r.ID, &r.WorkspaceID, &r.Priority, &r.MatchType, &r.MerchantPattern, &r.MCCCodes, &r.AccountID,
			&r.Direction, &r.MinAmount, &r.MaxAmount, &r.CategoryID, &r.TargetCategoryName, &r.PlannedIncomeName,
			&r.MarkAsTransfer, &r.RenameMerchant, &r.RequireReview, &r.IsActive, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := enrichRuleStatuses(ctx, tx, wsID, rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func GetRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Rule, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	var r Rule
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, priority, match_type, COALESCE(merchant_pattern, ''), mcc_codes, account_id,
		       direction, min_amount, max_amount, category_id, target_category_name, planned_income_name,
		       mark_as_transfer, rename_merchant, require_review, is_active, created_at, updated_at
		FROM categorization_rules
		WHERE id = $1 AND workspace_id = $2
	`, id, wsID).Scan(
		&r.ID, &r.WorkspaceID, &r.Priority, &r.MatchType, &r.MerchantPattern, &r.MCCCodes, &r.AccountID,
		&r.Direction, &r.MinAmount, &r.MaxAmount, &r.CategoryID, &r.TargetCategoryName, &r.PlannedIncomeName,
		&r.MarkAsTransfer, &r.RenameMerchant, &r.RequireReview, &r.IsActive, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRuleNotFound
		}
		return nil, err
	}
	slice := []Rule{r}
	if err := enrichRuleStatuses(ctx, tx, wsID, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

func CreateRule(ctx context.Context, tx pgx.Tx, req CreateRuleRequest) (*Rule, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	norm, err := normalizeRuleFields(
		req.MatchType, req.MerchantPattern, req.MCCCodes, req.Direction,
		req.MinAmount, req.MaxAmount,
		req.CategoryID, req.PlannedIncomeName, req.MarkAsTransfer, req.RenameMerchant,
	)
	if err != nil {
		return nil, err
	}

	var acctID *uuid.UUID
	if req.AccountID != nil && *req.AccountID != uuid.Nil {
		id := *req.AccountID
		acctID = &id
	}

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var nextPriority int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(priority), -1) + 1
		FROM categorization_rules
		WHERE workspace_id = $1
	`, wsID).Scan(&nextPriority); err != nil {
		return nil, err
	}

	var targetCatName *string
	if norm.CategoryID != nil {
		targetCatName, err = resolveCategoryDisplayName(ctx, tx, wsID, *norm.CategoryID)
		if err != nil {
			return nil, err
		}
	}

	r := Rule{
		ID:                 uuid.New(),
		WorkspaceID:        wsID,
		Priority:           nextPriority,
		MatchType:          norm.MatchType,
		MerchantPattern:    norm.MerchantPattern,
		MCCCodes:           norm.MCCCodes,
		AccountID:          acctID,
		Direction:          norm.Direction,
		MinAmount:          norm.MinAmount,
		MaxAmount:          norm.MaxAmount,
		CategoryID:         norm.CategoryID,
		TargetCategoryName: targetCatName,
		PlannedIncomeName:  norm.PlannedIncomeName,
		MarkAsTransfer:     norm.MarkAsTransfer,
		RenameMerchant:     norm.RenameMerchant,
		RequireReview:      req.RequireReview,
		IsActive:           isActive,
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO categorization_rules (
			id, workspace_id, priority, match_type, merchant_pattern, mcc_codes, account_id,
			direction, min_amount, max_amount, category_id, target_category_name, planned_income_name,
			mark_as_transfer, rename_merchant, require_review, is_active
		)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING created_at, updated_at
	`,
		r.ID, r.WorkspaceID, r.Priority, r.MatchType, r.MerchantPattern, r.MCCCodes, r.AccountID,
		r.Direction, r.MinAmount, r.MaxAmount, r.CategoryID, r.TargetCategoryName, r.PlannedIncomeName,
		r.MarkAsTransfer, r.RenameMerchant, r.RequireReview, r.IsActive,
	).Scan(&r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	slice := []Rule{r}
	if err := enrichRuleStatuses(ctx, tx, wsID, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

func UpdateRule(ctx context.Context, tx pgx.Tx, id uuid.UUID, req UpdateRuleRequest) (*Rule, error) {
	existing, err := GetRule(ctx, tx, id)
	if err != nil {
		return nil, err
	}

	norm, err := normalizeRuleFields(
		req.MatchType, req.MerchantPattern, req.MCCCodes, req.Direction,
		req.MinAmount, req.MaxAmount,
		req.CategoryID, req.PlannedIncomeName, req.MarkAsTransfer, req.RenameMerchant,
	)
	if err != nil {
		return nil, err
	}

	var acctID *uuid.UUID
	if req.AccountID != nil && *req.AccountID != uuid.Nil {
		v := *req.AccountID
		acctID = &v
	}

	isActive := existing.IsActive
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var targetCatName *string
	if norm.CategoryID != nil {
		targetCatName, err = resolveCategoryDisplayName(ctx, tx, existing.WorkspaceID, *norm.CategoryID)
		if err != nil {
			return nil, err
		}
	}

	existing.MatchType = norm.MatchType
	existing.MerchantPattern = norm.MerchantPattern
	existing.MCCCodes = norm.MCCCodes
	existing.AccountID = acctID
	existing.Direction = norm.Direction
	existing.MinAmount = norm.MinAmount
	existing.MaxAmount = norm.MaxAmount
	existing.CategoryID = norm.CategoryID
	existing.TargetCategoryName = targetCatName
	existing.PlannedIncomeName = norm.PlannedIncomeName
	existing.MarkAsTransfer = norm.MarkAsTransfer
	existing.RenameMerchant = norm.RenameMerchant
	existing.RequireReview = req.RequireReview
	existing.IsActive = isActive

	err = tx.QueryRow(ctx, `
		UPDATE categorization_rules
		SET match_type = $3,
		    merchant_pattern = NULLIF($4, ''),
		    mcc_codes = $5,
		    account_id = $6,
		    direction = $7,
		    min_amount = $8,
		    max_amount = $9,
		    category_id = $10,
		    target_category_name = $11,
		    planned_income_name = $12,
		    mark_as_transfer = $13,
		    rename_merchant = $14,
		    require_review = $15,
		    is_active = $16,
		    updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING updated_at
	`,
		existing.ID, existing.WorkspaceID, existing.MatchType, existing.MerchantPattern, existing.MCCCodes, existing.AccountID,
		existing.Direction, existing.MinAmount, existing.MaxAmount, existing.CategoryID, existing.TargetCategoryName, existing.PlannedIncomeName,
		existing.MarkAsTransfer, existing.RenameMerchant, existing.RequireReview, existing.IsActive,
	).Scan(&existing.UpdatedAt)
	if err != nil {
		return nil, err
	}
	slice := []Rule{*existing}
	if err := enrichRuleStatuses(ctx, tx, existing.WorkspaceID, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

func DeleteRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM categorization_rules WHERE id = $1 AND workspace_id = $2`, id, wsID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRuleNotFound
	}
	return nil
}

func ReorderRules(ctx context.Context, tx pgx.Tx, ruleIDs []uuid.UUID) ([]Rule, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	for idx, id := range ruleIDs {
		if _, err := tx.Exec(ctx, `
			UPDATE categorization_rules
			SET priority = $3, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, id, wsID, idx); err != nil {
			return nil, err
		}
	}
	return ListRules(ctx, tx)
}

// ApplyRulesToWorkspace evaluates active workspace rules in priority order against
// uncategorized, non-transfer, non-split parent transactions on budget accounts.
func ApplyRulesToWorkspace(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (int, error) {
	rules, err := ListRules(ctx, tx)
	if err != nil {
		return 0, err
	}
	return applyRulesToWorkspaceWithSet(ctx, tx, workspaceID, rules)
}

// ApplyRuleByID runs a single rule retroactively against uncategorized eligible transactions.
func ApplyRuleByID(ctx context.Context, tx pgx.Tx, ruleID uuid.UUID) (int, error) {
	rule, err := GetRule(ctx, tx, ruleID)
	if err != nil {
		return 0, err
	}
	if !rule.IsActive {
		return 0, nil
	}
	return applyRulesToWorkspaceWithSet(ctx, tx, rule.WorkspaceID, []Rule{*rule})
}

func applyRulesToWorkspaceWithSet(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, rules []Rule) (int, error) {
	activeRules := make([]Rule, 0, len(rules))
	needsIncomeLookup := false
	for _, r := range rules {
		if r.IsActive {
			activeRules = append(activeRules, r)
			if r.PlannedIncomeName != nil && *r.PlannedIncomeName != "" {
				needsIncomeLookup = true
			}
		}
	}
	if len(activeRules) == 0 {
		return 0, nil
	}

	type incomeKey struct {
		monthKey  string
		nameLower string
	}
	incomeMap := make(map[incomeKey]uuid.UUID)
	if needsIncomeLookup {
		iRows, err := tx.Query(ctx, `
			SELECT id, year_month, LOWER(TRIM(name))
			FROM monthly_planned_incomes
			WHERE workspace_id = $1
		`, workspaceID)
		if err != nil {
			return 0, err
		}
		for iRows.Next() {
			var id uuid.UUID
			var ym time.Time
			var nameLower string
			if err := iRows.Scan(&id, &ym, &nameLower); err != nil {
				iRows.Close()
				return 0, err
			}
			incomeMap[incomeKey{monthKey: ym.UTC().Format("2006-01"), nameLower: nameLower}] = id
		}
		iRows.Close()
		if err := iRows.Err(); err != nil {
			return 0, err
		}
	}

	rows, err := tx.Query(ctx, `
		SELECT t.id, t.account_id, t.amount, t.merchant_raw, t.merchant_clean, t.merchant_mcc,
		       COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) AS eff_month
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		WHERE t.workspace_id = $1
		  AND a.is_on_budget = TRUE
		  AND t.parent_transaction_id IS NULL
		  AND t.is_transfer = FALSE
		  AND t.is_debt_credit_excluded = FALSE
		  AND t.category_id IS NULL
		  AND t.planned_income_id IS NULL
		  AND NOT EXISTS (
			  SELECT 1 FROM transactions c
			  WHERE c.parent_transaction_id = t.id AND c.workspace_id = $1
		  )
		  AND NOT EXISTS (
			  SELECT 1 FROM month_end_rollover_runs r
			  WHERE r.workspace_id = $1
			    AND r.source_month = COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date)
		  )
	`, workspaceID)
	if err != nil {
		return 0, err
	}

	type candidate struct {
		id            uuid.UUID
		accountID     uuid.UUID
		amount        decimal.Decimal
		merchantRaw   string
		merchantClean *string
		merchantMCC   *string
		effMonth      time.Time
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.accountID, &c.amount, &c.merchantRaw, &c.merchantClean, &c.merchantMCC, &c.effMonth); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	activeCatsByMonth := make(map[string]map[uuid.UUID]string)
	updated := 0
	for _, c := range candidates {
		monthKey := c.effMonth.UTC().Format("2006-01")
		activeCats, loaded := activeCatsByMonth[monthKey]
		if !loaded {
			var catErr error
			activeCats, catErr = loadActiveCategoriesForMonth(ctx, tx, workspaceID, c.effMonth)
			if catErr != nil {
				return 0, catErr
			}
			activeCatsByMonth[monthKey] = activeCats
		}

		mtx := MatchableTx{
			MerchantRaw:   c.merchantRaw,
			MerchantClean: c.merchantClean,
			MerchantMCC:   c.merchantMCC,
			AccountID:     c.accountID,
			Amount:        c.amount,
		}
		var matched *Rule
		var resolvedIncomeID *uuid.UUID
		for i := range activeRules {
			r := &activeRules[i]
			if !RuleMatches(*r, mtx) {
				continue
			}
			if r.MarkAsTransfer {
				// Transfer/ignore rules require no category or planned income lookup.
			} else if r.PlannedIncomeName != nil && *r.PlannedIncomeName != "" {
				incID, ok := incomeMap[incomeKey{
					monthKey:  monthKey,
					nameLower: strings.ToLower(strings.TrimSpace(*r.PlannedIncomeName)),
				}]
				if !ok {
					// Planned income does not exist in this transaction's month; skip rule.
					continue
				}
				resolvedIncomeID = &incID
			} else {
				if r.CategoryID == nil {
					// Orphaned rule with deleted category; skip rule.
					continue
				}
				if _, ok := activeCats[*r.CategoryID]; !ok {
					// Target category does not exist in this transaction's budget month; skip rule.
					continue
				}
			}
			matched = r
			break
		}
		if matched == nil {
			continue
		}

		nextClean := c.merchantClean
		if matched.RenameMerchant != nil && strings.TrimSpace(*matched.RenameMerchant) != "" {
			v := strings.TrimSpace(*matched.RenameMerchant)
			nextClean = &v
		}

		var catID, incID *uuid.UUID
		if !matched.MarkAsTransfer {
			if matched.CategoryID != nil {
				catID = matched.CategoryID
			} else {
				incID = resolvedIncomeID
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET category_id = $3,
			    planned_income_id = $4,
			    is_manual_transfer = $5,
			    merchant_clean = $6,
			    categorized_by = 'RULE',
			    applied_rule_id = $7,
			    needs_review = $8
			WHERE id = $1 AND workspace_id = $2
		`, c.id, workspaceID, catID, incID, matched.MarkAsTransfer, nextClean, matched.ID, matched.RequireReview); err != nil {
			return 0, err
		}
		updated++
	}

	return updated, nil
}

// ApplySimilar assigns category_id or planned_income_id to matching transactions for the same merchant.
func ApplySimilar(ctx context.Context, tx pgx.Tx, req ApplySimilarRequest) (int, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return 0, err
	}

	pat := strings.TrimSpace(req.MerchantPattern)
	if pat == "" {
		return 0, fmt.Errorf("%w: merchant_pattern is required", ErrInvalidApplyRequest)
	}
	hasCat := req.CategoryID != nil && *req.CategoryID != uuid.Nil
	hasInc := req.PlannedIncomeID != nil && *req.PlannedIncomeID != uuid.Nil
	if hasCat == hasInc {
		return 0, fmt.Errorf("%w: exactly one of category_id or planned_income_id is required", ErrInvalidApplyRequest)
	}

	mt := strings.ToUpper(strings.TrimSpace(req.MatchType))
	if mt == "" {
		mt = MatchTypeContains
	}
	if !IsValidMatchType(mt) {
		return 0, fmt.Errorf("%w: invalid match_type", ErrInvalidApplyRequest)
	}
	if mt == MatchTypeRegex {
		if _, err := regexp.Compile("(?i)" + pat); err != nil {
			return 0, fmt.Errorf("%w: invalid regex pattern", ErrInvalidApplyRequest)
		}
	}

	dir := strings.ToUpper(strings.TrimSpace(req.Direction))
	if dir == "" {
		dir = DirectionAny
	}
	if dir != DirectionAny && dir != DirectionExpense && dir != DirectionInflow {
		return 0, fmt.Errorf("%w: invalid direction", ErrInvalidApplyRequest)
	}

	onlyUncat := true
	if req.OnlyUncategorized != nil {
		onlyUncat = *req.OnlyUncategorized
	}

	rows, err := tx.Query(ctx, `
		SELECT t.id, t.amount, t.merchant_raw, t.merchant_clean, t.category_id, t.planned_income_id
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		WHERE t.workspace_id = $1
		  AND a.is_on_budget = TRUE
		  AND t.parent_transaction_id IS NULL
		  AND t.is_transfer = FALSE
		  AND t.is_debt_credit_excluded = FALSE
		  AND NOT EXISTS (
			  SELECT 1 FROM transactions c
			  WHERE c.parent_transaction_id = t.id AND c.workspace_id = $1
		  )
	`, wsID)
	if err != nil {
		return 0, err
	}

	type rowItem struct {
		id            uuid.UUID
		amount        decimal.Decimal
		merchantRaw   string
		merchantClean *string
		categoryID    *uuid.UUID
		incomeID      *uuid.UUID
	}
	var candidates []rowItem
	for rows.Next() {
		var r rowItem
		if err := rows.Scan(&r.id, &r.amount, &r.merchantRaw, &r.merchantClean, &r.categoryID, &r.incomeID); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	updated := 0
	for _, c := range candidates {
		if onlyUncat && (c.categoryID != nil || c.incomeID != nil) {
			continue
		}
		if !DirectionMatches(dir, c.amount) {
			continue
		}
		if !PatternMatches(mt, pat, c.merchantRaw, c.merchantClean) {
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET category_id = $3,
			    planned_income_id = $4,
			    categorized_by = 'MANUAL',
			    applied_rule_id = NULL,
			    needs_review = FALSE
			WHERE id = $1 AND workspace_id = $2
		`, c.id, wsID, req.CategoryID, req.PlannedIncomeID); err != nil {
			return 0, err
		}
		updated++
	}
	return updated, nil
}
