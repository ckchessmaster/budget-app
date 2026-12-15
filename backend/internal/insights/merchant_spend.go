package insights

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type merchantParentTx struct {
	ID              uuid.UUID
	MerchantDisplay string
	Amount          decimal.Decimal
	TransactionDate time.Time
	CategoryID      *uuid.UUID
	CategoryName    string
	GroupName       string
	HasSplits       bool
	HasReceiptLink  bool
}

type merchantChildSplit struct {
	ParentTransactionID uuid.UUID
	Amount              decimal.Decimal
	CategoryID          *uuid.UUID
	CategoryName        string
	GroupName           string
}

func loadMerchantSpendInputs(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	startDate, endDate time.Time,
) ([]merchantParentTx, map[uuid.UUID][]merchantChildSplit, error) {
	pRows, err := tx.Query(ctx, `
		SELECT t.id,
		       COALESCE(NULLIF(TRIM(t.merchant_clean), ''), TRIM(t.merchant_raw)) AS merchant_display,
		       t.amount,
		       t.transaction_date,
		       t.category_id,
		       COALESCE(c.name, 'Uncategorized') AS category_name,
		       COALESCE(c.group_name, '') AS group_name,
		       EXISTS (
		           SELECT 1 FROM transactions ch
		           WHERE ch.parent_transaction_id = t.id AND ch.workspace_id = t.workspace_id
		       ) AS has_splits,
		       EXISTS (
		           SELECT 1
		           FROM transaction_receipt_links trl
		           INNER JOIN receipts r ON r.id = trl.receipt_id AND r.workspace_id = trl.workspace_id
		           WHERE trl.transaction_id = t.id AND trl.workspace_id = t.workspace_id
		       ) AS has_receipt_link
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		LEFT JOIN categories c ON c.id = t.category_id AND c.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND t.parent_transaction_id IS NULL
		  AND t.is_transfer = FALSE
		  AND a.is_on_budget = TRUE
		  AND t.planned_income_id IS NULL
		  AND t.amount <> 0
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
	`, wsID, startDate, endDate)
	if err != nil {
		return nil, nil, fmt.Errorf("query merchant parent transactions: %w", err)
	}
	defer pRows.Close()

	parents := make([]merchantParentTx, 0)
	splitParentIDs := make([]uuid.UUID, 0)
	for pRows.Next() {
		var row merchantParentTx
		if err := pRows.Scan(
			&row.ID,
			&row.MerchantDisplay,
			&row.Amount,
			&row.TransactionDate,
			&row.CategoryID,
			&row.CategoryName,
			&row.GroupName,
			&row.HasSplits,
			&row.HasReceiptLink,
		); err != nil {
			return nil, nil, fmt.Errorf("scan merchant parent transaction: %w", err)
		}
		parents = append(parents, row)
		if row.HasSplits {
			splitParentIDs = append(splitParentIDs, row.ID)
		}
	}
	if err := pRows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate merchant parent transactions: %w", err)
	}

	childrenByParent := make(map[uuid.UUID][]merchantChildSplit)
	if len(splitParentIDs) > 0 {
		cRows, err := tx.Query(ctx, `
			SELECT ch.parent_transaction_id,
			       ch.amount,
			       ch.category_id,
			       COALESCE(c.name, 'Uncategorized') AS category_name,
			       COALESCE(c.group_name, '') AS group_name
			FROM transactions ch
			LEFT JOIN categories c ON c.id = ch.category_id AND c.workspace_id = ch.workspace_id
			WHERE ch.workspace_id = $1
			  AND ch.parent_transaction_id = ANY($2)
			  AND ch.planned_income_id IS NULL
		`, wsID, splitParentIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("query merchant child splits: %w", err)
		}
		defer cRows.Close()

		for cRows.Next() {
			var row merchantChildSplit
			if err := cRows.Scan(
				&row.ParentTransactionID,
				&row.Amount,
				&row.CategoryID,
				&row.CategoryName,
				&row.GroupName,
			); err != nil {
				return nil, nil, fmt.Errorf("scan merchant child split: %w", err)
			}
			childrenByParent[row.ParentTransactionID] = append(childrenByParent[row.ParentTransactionID], row)
		}
		if err := cRows.Err(); err != nil {
			return nil, nil, fmt.Errorf("iterate merchant child splits: %w", err)
		}
	}

	return parents, childrenByParent, nil
}

// BuildMerchantSpend aggregates normalized merchant spend and multi-category split breakdowns
// while counting each parent outflow purchase strictly once.
func BuildMerchantSpend(
	parents []merchantParentTx,
	childrenByParent map[uuid.UUID][]merchantChildSplit,
	limit int,
) MerchantSpendSummary {
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	type nameVariant struct {
		count      int
		latestDate time.Time
	}
	type catSliceAccum struct {
		categoryID   *uuid.UUID
		categoryName string
		groupName    string
		amount       decimal.Decimal
	}
	type merchantAccum struct {
		key               string
		variants          map[string]*nameVariant
		totalSpend        decimal.Decimal
		txCount           int
		splitTxCount      int
		receiptSplitCount int
		categories        map[string]*catSliceAccum
	}

	merchants := make(map[string]*merchantAccum)

	recordCategory := func(m *merchantAccum, catID *uuid.UUID, catName, groupName string, spend decimal.Decimal) {
		catKey := "uncategorized"
		if catID != nil {
			catKey = catID.String()
		}
		if catName == "" {
			catName = "Uncategorized"
		}
		slice, ok := m.categories[catKey]
		if !ok {
			var idCopy *uuid.UUID
			if catID != nil {
				v := *catID
				idCopy = &v
			}
			slice = &catSliceAccum{
				categoryID:   idCopy,
				categoryName: catName,
				groupName:    groupName,
			}
			m.categories[catKey] = slice
		}
		slice.amount = slice.amount.Add(spend)
	}

	ensureMerchant := func(rawDisplay string, txDate time.Time) *merchantAccum {
		display := strings.TrimSpace(rawDisplay)
		if display == "" {
			display = "Unknown Merchant"
		}
		key := strings.ToLower(display)
		m, ok := merchants[key]
		if !ok {
			m = &merchantAccum{
				key:        key,
				variants:   make(map[string]*nameVariant),
				categories: make(map[string]*catSliceAccum),
			}
			merchants[key] = m
		}
		nv, vok := m.variants[display]
		if !vok {
			nv = &nameVariant{latestDate: txDate}
			m.variants[display] = nv
		}
		nv.count++
		if txDate.After(nv.latestDate) {
			nv.latestDate = txDate
		}
		return m
	}

	for _, p := range parents {
		if p.HasSplits {
			children := childrenByParent[p.ID]
			if len(children) == 0 {
				continue
			}
			m := ensureMerchant(p.MerchantDisplay, p.TransactionDate)
			if p.Amount.IsNegative() {
				m.txCount++
				m.splitTxCount++
				if p.HasReceiptLink {
					m.receiptSplitCount++
				}
			}
			for _, ch := range children {
				spend := ch.Amount.Neg()
				m.totalSpend = m.totalSpend.Add(spend)
				recordCategory(m, ch.CategoryID, ch.CategoryName, ch.GroupName, spend)
			}
			continue
		}

		// Exclude uncategorized inflows (e.g., paychecks without planned_income_id)
		if p.Amount.GreaterThanOrEqual(decimal.Zero) && p.CategoryID == nil {
			continue
		}

		m := ensureMerchant(p.MerchantDisplay, p.TransactionDate)
		spend := p.Amount.Neg()
		m.totalSpend = m.totalSpend.Add(spend)
		if p.Amount.IsNegative() {
			m.txCount++
		}
		recordCategory(m, p.CategoryID, p.CategoryName, p.GroupName, spend)
	}

	hundred := decimal.NewFromInt(100)
	rows := make([]TopMerchantRow, 0, len(merchants))
	summaryTotalSpend := decimal.Zero
	summarySplitCount := 0

	for _, m := range merchants {
		totalSpend := m.totalSpend.Round(2)
		if !totalSpend.IsPositive() || m.txCount == 0 {
			continue
		}

		// Pick canonical display name: highest frequency, then most recent date, then lexicographical
		bestName := ""
		var bestVariant *nameVariant
		for name, v := range m.variants {
			if bestVariant == nil ||
				v.count > bestVariant.count ||
				(v.count == bestVariant.count && v.latestDate.After(bestVariant.latestDate)) ||
				(v.count == bestVariant.count && v.latestDate.Equal(bestVariant.latestDate) && name < bestName) {
				bestName = name
				bestVariant = v
			}
		}

		slices := make([]MerchantCategorySlice, 0, len(m.categories))
		for _, s := range m.categories {
			amt := s.amount.Round(2)
			if amt.IsZero() {
				continue
			}
			share := amt.Mul(hundred).Div(totalSpend).Round(1)
			slices = append(slices, MerchantCategorySlice{
				CategoryID:   s.categoryID,
				CategoryName: s.categoryName,
				GroupName:    s.groupName,
				Amount:       amt,
				SharePct:     share,
			})
		}

		sort.Slice(slices, func(i, j int) bool {
			if !slices[i].Amount.Equal(slices[j].Amount) {
				return slices[i].Amount.GreaterThan(slices[j].Amount)
			}
			return slices[i].CategoryName < slices[j].CategoryName
		})

		avgAmt := totalSpend.Div(decimal.NewFromInt(int64(m.txCount))).Round(2)
		isExpandable := m.splitTxCount > 0 || len(slices) > 1

		summaryTotalSpend = summaryTotalSpend.Add(totalSpend)
		summarySplitCount += m.splitTxCount

		rows = append(rows, TopMerchantRow{
			MerchantKey:           m.key,
			MerchantName:          bestName,
			TotalSpend:            totalSpend,
			TransactionCount:      m.txCount,
			AvgTransactionAmount:  avgAmt,
			SplitTransactionCount: m.splitTxCount,
			ReceiptSplitCount:     m.receiptSplitCount,
			IsExpandable:          isExpandable,
			CategoryBreakdown:     slices,
		})
	}

	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].TotalSpend.Equal(rows[j].TotalSpend) {
			return rows[i].TotalSpend.GreaterThan(rows[j].TotalSpend)
		}
		if rows[i].TransactionCount != rows[j].TransactionCount {
			return rows[i].TransactionCount > rows[j].TransactionCount
		}
		return rows[i].MerchantName < rows[j].MerchantName
	})

	totalMerchantCount := len(rows)
	if len(rows) > limit {
		rows = rows[:limit]
	}

	return MerchantSpendSummary{
		TotalMerchantCount: totalMerchantCount,
		TotalSpend:         summaryTotalSpend.Round(2),
		SplitPurchaseCount: summarySplitCount,
		Merchants:          rows,
	}
}
