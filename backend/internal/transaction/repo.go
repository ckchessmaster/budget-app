package transaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type Origin string

const (
	OriginBankFeed      Origin = "BANK_FEED"
	OriginManualOffline Origin = "MANUAL_OFFLINE"
	OriginRecurring     Origin = "RECURRING"
)

type Status string

const (
	StatusPending Status = "PENDING"
	StatusPosted  Status = "POSTED"
)

var (
	ErrTransactionNotFound    = errors.New("transaction not found")
	ErrSplitSumMismatch       = errors.New("split amounts must equal total_amount")
	ErrSplitTooFewItems       = errors.New("at least 2 splits are required")
	ErrSplitSignMismatch      = errors.New("split amounts must match transaction sign")
	ErrSplitCategoryRequired  = errors.New("every split must have a category or planned income")
	ErrCannotSplitTransaction = errors.New("transaction cannot be split")
	ErrEmptyMerchant          = errors.New("merchant_raw is required")
	ErrMissingAccountID       = errors.New("account_id is required")
	ErrInvalidBudgetMonth     = errors.New("invalid budget_month")
	ErrMonthClosed            = errors.New("month is closed and locked")
	ErrInvalidMergeSource     = errors.New("source transaction must be a pending parent transaction")
	ErrInvalidMergeTarget     = errors.New("target transaction must be a posted parent transaction on the same account")
	ErrInvalidTransferLink    = errors.New("invalid transfer link request")
	ErrInvalidBulkAction      = errors.New("invalid bulk transaction action")
	ErrInvalidAlertDismissal  = errors.New("alert id or dismiss_all is required")
	// ErrInvalidDebtCreditExclusion reports an attempt to mark a transaction as a
	// balance-only debt reduction when it is not a positive credit on a DEBT_PAYDOWN
	// credit card (e.g. a debit, a split parent, or a PAY_IN_FULL card).
	ErrInvalidDebtCreditExclusion = errors.New("only a positive credit on a debt-paydown credit card can be applied as debt reduction")
)

// Machine-readable rejection codes for a queued offline item. The durable replay reports
// them to the browser so it can ask the user to fix one specific entry instead of retrying
// it forever, so these strings are part of the wire contract rather than prose.
const (
	ReasonInvalidTransactionDate = "invalid_transaction_date"
	ReasonEmptyMerchant          = "empty_merchant"
	ReasonMissingAccountID       = "missing_account_id"
	ReasonUnknownAccount         = "unknown_account"
	ReasonUnknownCategory        = "unknown_category"
)

type Transaction struct {
	ID                          uuid.UUID        `json:"id"`
	WorkspaceID                 uuid.UUID        `json:"workspace_id"`
	AccountID                   uuid.UUID        `json:"account_id"`
	ParentTransactionID         *uuid.UUID       `json:"parent_transaction_id"`
	ExternalTransactionID       *string          `json:"external_transaction_id"`
	ClientID                    *string          `json:"client_id,omitempty"`
	Origin                      Origin           `json:"origin"`
	Status                      Status           `json:"status"`
	Amount                      decimal.Decimal  `json:"amount"`
	MerchantRaw                 string           `json:"merchant_raw"`
	MerchantClean               *string          `json:"merchant_clean"`
	CategoryID                  *uuid.UUID       `json:"category_id"`
	PlannedIncomeID             *uuid.UUID       `json:"planned_income_id"`
	TransferLinkedTransactionID *uuid.UUID       `json:"transfer_linked_transaction_id"`
	IsTransfer                  bool             `json:"is_transfer"`
	IsSyntheticTransfer         bool             `json:"is_synthetic_transfer,omitempty"`
	SettledDelta                *decimal.Decimal `json:"settled_delta,omitempty"`
	CategorizedBy               string           `json:"categorized_by"`
	AppliedRuleID               *uuid.UUID       `json:"applied_rule_id,omitempty"`
	NeedsReview                 bool             `json:"needs_review"`
	ReviewIgnored               bool             `json:"review_ignored"`
	IsDebtCreditExcluded        bool             `json:"is_debt_credit_excluded"`
	PendingDropped              bool             `json:"pending_dropped"`
	PendingMissingSince         *time.Time       `json:"pending_missing_since,omitempty"`
	TransactionDate             time.Time        `json:"transaction_date"`
	BudgetMonth                 *time.Time       `json:"budget_month"`
	UserNotes                   *string          `json:"user_notes"`
	IsCleared                   bool             `json:"is_cleared"`
	CreatedAt                   time.Time        `json:"created_at"`
	Splits                      []Transaction    `json:"splits,omitempty"`
	LinkedReceiptIDs            []uuid.UUID      `json:"linked_receipt_ids,omitempty"`
}

type SplitItem struct {
	Amount          decimal.Decimal `json:"amount"`
	CategoryID      *uuid.UUID      `json:"category_id"`
	PlannedIncomeID *uuid.UUID      `json:"planned_income_id,omitempty"`
	UserNotes       string          `json:"user_notes"`
}

type ReplaceSplitsRequest struct {
	Splits          []SplitItem `json:"splits"`
	CategoryID      *uuid.UUID  `json:"category_id,omitempty"`
	PlannedIncomeID *uuid.UUID  `json:"planned_income_id,omitempty"`
}

type CreateSplitTransactionRequest struct {
	AccountID       uuid.UUID       `json:"account_id"`
	TotalAmount     decimal.Decimal `json:"total_amount"`
	MerchantRaw     string          `json:"merchant_raw"`
	MerchantClean   *string         `json:"merchant_clean,omitempty"`
	CategoryID      *uuid.UUID      `json:"category_id,omitempty"`
	PlannedIncomeID *uuid.UUID      `json:"planned_income_id,omitempty"`
	Origin          Origin          `json:"origin,omitempty"`
	Status          Status          `json:"status,omitempty"`
	TransactionDate time.Time       `json:"transaction_date"`
	UserNotes       string          `json:"user_notes,omitempty"`
	IsCleared       *bool           `json:"is_cleared,omitempty"`
	Splits          []SplitItem     `json:"splits,omitempty"`

	// ClientID is the offline queue's idempotency key. It is empty on every synchronous
	// path, where the request itself is the once-only boundary.
	ClientID string `json:"client_id,omitempty"`
}

type UpdateTransactionRequest struct {
	CategoryID         *uuid.UUID       `json:"category_id"`
	ClearCategory      bool             `json:"clear_category"`
	PlannedIncomeID    *uuid.UUID       `json:"planned_income_id"`
	ClearPlannedIncome bool             `json:"clear_planned_income"`
	MerchantClean      *string          `json:"merchant_clean"`
	UserNotes          *string          `json:"user_notes"`
	Status             *Status          `json:"status"`
	IsCleared          *bool            `json:"is_cleared"`
	Amount             *decimal.Decimal `json:"amount"`
	ApproveReview      bool             `json:"approve_review"`
	BudgetMonth        *string          `json:"budget_month"`
	ClearBudgetMonth   bool             `json:"clear_budget_month"`
	ReviewIgnored      *bool            `json:"review_ignored"`

	// IsDebtCreditExcluded marks a positive credit on a DEBT_PAYDOWN credit card as a
	// balance-only debt reduction (statement credit, points redemption, or the card-side
	// leg of a bank payment). Setting it true clears the category/income assignment and
	// removes the row from budget math and To Review; setting it false restores it for
	// categorization.
	IsDebtCreditExcluded *bool `json:"is_debt_credit_excluded"`
}

type TransactionFilter struct {
	AccountID  *uuid.UUID `form:"account_id"`
	CategoryID *uuid.UUID `form:"category_id"`
	Status     *string    `form:"status"`
	Month      *time.Time `form:"month"`
	ToReview   bool       `form:"to_review"`
	Page       int        `form:"page,default=1"`
	Limit      int        `form:"limit,default=50"`
}

type Repo interface {
	Create(ctx context.Context, tx pgx.Tx, t *Transaction) error
	GetByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Transaction, error)
	GetByClientID(ctx context.Context, tx pgx.Tx, clientID string) (*Transaction, error)
	List(ctx context.Context, tx pgx.Tx, filter TransactionFilter) ([]Transaction, int, error)
	ListMergeCandidates(ctx context.Context, tx pgx.Tx, pending *Transaction) ([]Transaction, error)
	ListTransferCandidates(ctx context.Context, tx pgx.Tx, source *Transaction) ([]Transaction, error)
	Update(ctx context.Context, tx pgx.Tx, t *Transaction) error
	IgnoreReviewBefore(ctx context.Context, tx pgx.Tx, beforeMonth time.Time) (int64, error)
	Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	RecordPendingTombstone(ctx context.Context, tx pgx.Tx, externalTxID, reason string) error
	DeleteSplitsByParent(ctx context.Context, tx pgx.Tx, parentID uuid.UUID) error
	PropagateParentFieldsToSplits(ctx context.Context, tx pgx.Tx, parent *Transaction) error
	ReparentSplits(ctx context.Context, tx pgx.Tx, sourceParentID, targetParentID uuid.UUID, target *Transaction, adjustmentAmount decimal.Decimal) error
	MigrateReceiptLinks(ctx context.Context, tx pgx.Tx, sourceTxID, targetTxID uuid.UUID) error
}

type pgRepo struct{}

func NewRepo() Repo {
	return &pgRepo{}
}

func resolveWorkspaceID(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
	return db.ActiveWorkspaceID(ctx, tx)
}

func (r *pgRepo) Create(ctx context.Context, tx pgx.Tx, t *Transaction) error {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	if t.WorkspaceID == uuid.Nil {
		wsID, err := resolveWorkspaceID(ctx, tx)
		if err != nil {
			return err
		}
		t.WorkspaceID = wsID
	}
	if t.Origin == "" {
		t.Origin = OriginManualOffline
	}
	if t.Status == "" {
		t.Status = StatusPosted
	}
	if t.CategorizedBy == "" {
		t.CategorizedBy = "MANUAL"
	}

	var budgetMonthStr *string
	if t.BudgetMonth != nil {
		s := t.BudgetMonth.UTC().Format("2006-01-02")
		budgetMonthStr = &s
	}

	return tx.QueryRow(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, parent_transaction_id, external_transaction_id,
			origin, status, amount, merchant_raw, merchant_clean, category_id, planned_income_id,
			transfer_linked_transaction_id, categorized_by, applied_rule_id, needs_review, review_ignored,
			transaction_date, budget_month, user_notes, is_cleared, client_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
		RETURNING is_transfer, created_at
	`,
		t.ID, t.WorkspaceID, t.AccountID, t.ParentTransactionID, t.ExternalTransactionID,
		string(t.Origin), string(t.Status), t.Amount.Round(2), t.MerchantRaw, t.MerchantClean, t.CategoryID, t.PlannedIncomeID,
		t.TransferLinkedTransactionID, t.CategorizedBy, t.AppliedRuleID, t.NeedsReview, t.ReviewIgnored,
		t.TransactionDate.UTC().Format("2006-01-02"), budgetMonthStr, t.UserNotes, t.IsCleared,
		t.ClientID,
	).Scan(&t.IsTransfer, &t.CreatedAt)
}

func (r *pgRepo) GetByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Transaction, error) {
	return r.getBy(ctx, tx, "id = $1", id)
}

// GetByClientID resolves a queued offline item to the transaction that already carries its
// idempotency key. Only parent rows are considered: a split child inherits its parent's key
// space and must never be mistaken for the item itself.
func (r *pgRepo) GetByClientID(ctx context.Context, tx pgx.Tx, clientID string) (*Transaction, error) {
	return r.getBy(ctx, tx, "client_id = $1 AND parent_transaction_id IS NULL", clientID)
}

// getBy is the single-row read behind every transaction lookup. The workspace filter comes
// from the RLS session rather than the caller so no lookup path can forget it.
func (r *pgRepo) getBy(ctx context.Context, tx pgx.Tx, predicate string, args ...any) (*Transaction, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	var t Transaction
	var originStr, statusStr string
	queryArgs := append(args, wsID)
	err = tx.QueryRow(ctx, fmt.Sprintf(`
		SELECT id, workspace_id, account_id, parent_transaction_id, external_transaction_id,
		       origin, status, amount, merchant_raw, merchant_clean, category_id, planned_income_id,
		       transfer_linked_transaction_id, is_transfer, is_synthetic_transfer, settled_delta, categorized_by, applied_rule_id, needs_review, review_ignored, is_debt_credit_excluded,
		       pending_dropped, pending_missing_since,
		       transaction_date, budget_month, user_notes, is_cleared, created_at
		FROM transactions
		WHERE %s AND workspace_id = $%d
	`, predicate, len(queryArgs)), queryArgs...).Scan(
		&t.ID, &t.WorkspaceID, &t.AccountID, &t.ParentTransactionID, &t.ExternalTransactionID,
		&originStr, &statusStr, &t.Amount, &t.MerchantRaw, &t.MerchantClean, &t.CategoryID, &t.PlannedIncomeID,
		&t.TransferLinkedTransactionID, &t.IsTransfer, &t.IsSyntheticTransfer, &t.SettledDelta, &t.CategorizedBy, &t.AppliedRuleID, &t.NeedsReview, &t.ReviewIgnored, &t.IsDebtCreditExcluded,
		&t.PendingDropped, &t.PendingMissingSince,
		&t.TransactionDate, &t.BudgetMonth, &t.UserNotes, &t.IsCleared, &t.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	t.Origin = Origin(originStr)
	t.Status = Status(statusStr)

	splits, err := r.listSplitsByParent(ctx, tx, wsID, t.ID)
	if err != nil {
		return nil, err
	}
	t.Splits = splits

	receiptMap, err := r.listReceiptLinksByTxIDs(ctx, tx, wsID, []uuid.UUID{t.ID})
	if err != nil {
		return nil, err
	}
	t.LinkedReceiptIDs = receiptMap[t.ID]
	return &t, nil
}

func (r *pgRepo) listSplitsByParent(ctx context.Context, tx pgx.Tx, wsID, parentID uuid.UUID) ([]Transaction, error) {
	byParent, err := r.listSplitsByParents(ctx, tx, wsID, []uuid.UUID{parentID})
	if err != nil {
		return nil, err
	}
	return byParent[parentID], nil
}

func (r *pgRepo) listSplitsByParents(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, parentIDs []uuid.UUID) (map[uuid.UUID][]Transaction, error) {
	out := make(map[uuid.UUID][]Transaction)
	if len(parentIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT id, workspace_id, account_id, parent_transaction_id, external_transaction_id,
		       origin, status, amount, merchant_raw, merchant_clean, category_id, planned_income_id,
		       transfer_linked_transaction_id, is_transfer, settled_delta, categorized_by, applied_rule_id, needs_review, review_ignored,
		       pending_dropped, pending_missing_since,
		       transaction_date, budget_month, user_notes, is_cleared, created_at
		FROM transactions
		WHERE workspace_id = $1 AND parent_transaction_id = ANY($2)
		ORDER BY created_at ASC
	`, wsID, parentIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var s Transaction
		var originStr, statusStr string
		if err := rows.Scan(
			&s.ID, &s.WorkspaceID, &s.AccountID, &s.ParentTransactionID, &s.ExternalTransactionID,
			&originStr, &statusStr, &s.Amount, &s.MerchantRaw, &s.MerchantClean, &s.CategoryID, &s.PlannedIncomeID,
			&s.TransferLinkedTransactionID, &s.IsTransfer, &s.SettledDelta, &s.CategorizedBy, &s.AppliedRuleID, &s.NeedsReview, &s.ReviewIgnored,
			&s.PendingDropped, &s.PendingMissingSince,
			&s.TransactionDate, &s.BudgetMonth, &s.UserNotes, &s.IsCleared, &s.CreatedAt,
		); err != nil {
			return nil, err
		}
		s.Origin = Origin(originStr)
		s.Status = Status(statusStr)
		if s.ParentTransactionID != nil {
			out[*s.ParentTransactionID] = append(out[*s.ParentTransactionID], s)
		}
	}
	return out, rows.Err()
}

func (r *pgRepo) List(ctx context.Context, tx pgx.Tx, filter TransactionFilter) ([]Transaction, int, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, 0, err
	}
	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Limit > 200 {
		filter.Limit = 200
	}

	where := []string{"workspace_id = $1", "parent_transaction_id IS NULL"}
	args := []any{wsID}
	argIdx := 2

	if filter.AccountID != nil {
		where = append(where, fmt.Sprintf("account_id = $%d", argIdx))
		args = append(args, *filter.AccountID)
		argIdx++
	}
	if filter.CategoryID != nil {
		where = append(where, fmt.Sprintf("(category_id = $%d OR EXISTS (SELECT 1 FROM transactions c WHERE c.parent_transaction_id = transactions.id AND c.workspace_id = $1 AND c.category_id = $%d))", argIdx, argIdx))
		args = append(args, *filter.CategoryID)
		argIdx++
	}
	if filter.Status != nil && *filter.Status != "" {
		where = append(where, fmt.Sprintf("status = $%d", argIdx))
		args = append(args, *filter.Status)
		argIdx++
	}
	if filter.Month != nil {
		m := filter.Month.UTC()
		start := time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, 1, 0)
		where = append(where, fmt.Sprintf("COALESCE(budget_month, date_trunc('month', transaction_date::timestamp)::date) >= $%d AND COALESCE(budget_month, date_trunc('month', transaction_date::timestamp)::date) < $%d", argIdx, argIdx+1))
		args = append(args, start.Format("2006-01-02"), end.Format("2006-01-02"))
		argIdx += 2
	}
	if filter.ToReview {
		where = append(where, `review_ignored = FALSE AND is_debt_credit_excluded = FALSE AND (
			(status = 'PENDING' AND pending_dropped = TRUE)
			OR (
				is_transfer = FALSE
				AND EXISTS (SELECT 1 FROM accounts a WHERE a.id = transactions.account_id AND a.workspace_id = $1 AND a.is_on_budget = TRUE)
				AND (
					needs_review = TRUE
					OR (
						NOT EXISTS (SELECT 1 FROM transactions c WHERE c.parent_transaction_id = transactions.id AND c.workspace_id = $1)
						AND category_id IS NULL
						AND planned_income_id IS NULL
					)
					OR EXISTS (
						SELECT 1 FROM transactions c
						WHERE c.parent_transaction_id = transactions.id
						  AND c.workspace_id = $1
						  AND c.category_id IS NULL
						  AND c.planned_income_id IS NULL
					)
				)
			)
		)`)
	}

	whereClause := strings.Join(where, " AND ")

	var total int
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM transactions WHERE %s", whereClause)
	if err := tx.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (filter.Page - 1) * filter.Limit
	listArgs := append(args, filter.Limit, offset)
	listQuery := fmt.Sprintf(`
		SELECT id, workspace_id, account_id, parent_transaction_id, external_transaction_id,
		       origin, status, amount, merchant_raw, merchant_clean, category_id, planned_income_id,
		       transfer_linked_transaction_id, is_transfer, is_synthetic_transfer, settled_delta, categorized_by, applied_rule_id, needs_review, review_ignored, is_debt_credit_excluded,
		       pending_dropped, pending_missing_since,
		       transaction_date, budget_month, user_notes, is_cleared, created_at
		FROM transactions
		WHERE %s
		ORDER BY transaction_date DESC, created_at DESC
		LIMIT $%d OFFSET $%d
	`, whereClause, argIdx, argIdx+1)

	rows, err := tx.Query(ctx, listQuery, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var result []Transaction
	for rows.Next() {
		var t Transaction
		var originStr, statusStr string
		if err := rows.Scan(
			&t.ID, &t.WorkspaceID, &t.AccountID, &t.ParentTransactionID, &t.ExternalTransactionID,
			&originStr, &statusStr, &t.Amount, &t.MerchantRaw, &t.MerchantClean, &t.CategoryID, &t.PlannedIncomeID,
			&t.TransferLinkedTransactionID, &t.IsTransfer, &t.IsSyntheticTransfer, &t.SettledDelta, &t.CategorizedBy, &t.AppliedRuleID, &t.NeedsReview, &t.ReviewIgnored, &t.IsDebtCreditExcluded,
			&t.PendingDropped, &t.PendingMissingSince,
			&t.TransactionDate, &t.BudgetMonth, &t.UserNotes, &t.IsCleared, &t.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		t.Origin = Origin(originStr)
		t.Status = Status(statusStr)
		result = append(result, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	if len(result) > 0 {
		txIDs := make([]uuid.UUID, 0, len(result))
		for i := range result {
			txIDs = append(txIDs, result[i].ID)
		}
		splitsMap, err := r.listSplitsByParents(ctx, tx, wsID, txIDs)
		if err != nil {
			return nil, 0, err
		}
		receiptMap, err := r.listReceiptLinksByTxIDs(ctx, tx, wsID, txIDs)
		if err != nil {
			return nil, 0, err
		}
		for i := range result {
			if splits := splitsMap[result[i].ID]; len(splits) > 0 {
				result[i].Splits = splits
			}
			if links := receiptMap[result[i].ID]; len(links) > 0 {
				result[i].LinkedReceiptIDs = links
			}
		}
	}

	return result, total, nil
}

func (r *pgRepo) ListMergeCandidates(ctx context.Context, tx pgx.Tx, pending *Transaction) ([]Transaction, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	fromDate := pending.TransactionDate.UTC().AddDate(0, 0, -14).Format("2006-01-02")
	toDate := pending.TransactionDate.UTC().AddDate(0, 0, 14).Format("2006-01-02")
	refDate := pending.TransactionDate.UTC().Format("2006-01-02")

	rows, err := tx.Query(ctx, `
		SELECT id, workspace_id, account_id, parent_transaction_id, external_transaction_id,
		       origin, status, amount, merchant_raw, merchant_clean, category_id, planned_income_id,
		       transfer_linked_transaction_id, is_transfer, settled_delta, categorized_by, applied_rule_id, needs_review, review_ignored,
		       pending_dropped, pending_missing_since,
		       transaction_date, budget_month, user_notes, is_cleared, created_at
		FROM transactions
		WHERE workspace_id = $1
		  AND parent_transaction_id IS NULL
		  AND status = 'POSTED'
		  AND account_id = $2
		  AND id <> $3
		  AND transaction_date >= $4::date
		  AND transaction_date <= $5::date
		ORDER BY (CASE WHEN amount = $6 THEN 0 ELSE 1 END) ASC,
		         ABS(transaction_date - $7::date) ASC,
		         created_at DESC
		LIMIT 20
	`, wsID, pending.AccountID, pending.ID, fromDate, toDate, pending.Amount.Round(2), refDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Transaction
	for rows.Next() {
		var t Transaction
		var originStr, statusStr string
		if err := rows.Scan(
			&t.ID, &t.WorkspaceID, &t.AccountID, &t.ParentTransactionID, &t.ExternalTransactionID,
			&originStr, &statusStr, &t.Amount, &t.MerchantRaw, &t.MerchantClean, &t.CategoryID, &t.PlannedIncomeID,
			&t.TransferLinkedTransactionID, &t.IsTransfer, &t.SettledDelta, &t.CategorizedBy, &t.AppliedRuleID, &t.NeedsReview, &t.ReviewIgnored,
			&t.PendingDropped, &t.PendingMissingSince,
			&t.TransactionDate, &t.BudgetMonth, &t.UserNotes, &t.IsCleared, &t.CreatedAt,
		); err != nil {
			return nil, err
		}
		t.Origin = Origin(originStr)
		t.Status = Status(statusStr)
		result = append(result, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range result {
		splits, err := r.listSplitsByParent(ctx, tx, wsID, result[i].ID)
		if err != nil {
			return nil, err
		}
		result[i].Splits = splits
	}
	return result, nil
}

func (r *pgRepo) ListTransferCandidates(ctx context.Context, tx pgx.Tx, source *Transaction) ([]Transaction, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	fromDate := source.TransactionDate.UTC().AddDate(0, 0, -7).Format("2006-01-02")
	toDate := source.TransactionDate.UTC().AddDate(0, 0, 7).Format("2006-01-02")
	refDate := source.TransactionDate.UTC().Format("2006-01-02")
	oppositeAmt := source.Amount.Neg().Round(2)

	rows, err := tx.Query(ctx, `
		SELECT t.id, t.workspace_id, t.account_id, t.parent_transaction_id, t.external_transaction_id,
		       t.origin, t.status, t.amount, t.merchant_raw, t.merchant_clean, t.category_id, t.planned_income_id,
		       t.transfer_linked_transaction_id, t.is_transfer, t.is_synthetic_transfer, t.settled_delta, t.categorized_by, t.applied_rule_id, t.needs_review, t.review_ignored, t.is_debt_credit_excluded,
		       t.pending_dropped, t.pending_missing_since,
		       t.transaction_date, t.budget_month, t.user_notes, t.is_cleared, t.created_at
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND t.parent_transaction_id IS NULL
		  AND t.transfer_linked_transaction_id IS NULL
		  AND t.is_debt_credit_excluded = FALSE
		  AND t.account_id <> $2
		  AND a.is_on_budget = TRUE
		  AND t.id <> $3
		  AND t.transaction_date >= $4::date
		  AND t.transaction_date <= $5::date
		  AND t.amount = $6
		ORDER BY ABS(t.transaction_date - $7::date) ASC, t.created_at DESC
		LIMIT 20
	`, wsID, source.AccountID, source.ID, fromDate, toDate, oppositeAmt, refDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Transaction
	for rows.Next() {
		var t Transaction
		var originStr, statusStr string
		if err := rows.Scan(
			&t.ID, &t.WorkspaceID, &t.AccountID, &t.ParentTransactionID, &t.ExternalTransactionID,
			&originStr, &statusStr, &t.Amount, &t.MerchantRaw, &t.MerchantClean, &t.CategoryID, &t.PlannedIncomeID,
			&t.TransferLinkedTransactionID, &t.IsTransfer, &t.IsSyntheticTransfer, &t.SettledDelta, &t.CategorizedBy, &t.AppliedRuleID, &t.NeedsReview, &t.ReviewIgnored, &t.IsDebtCreditExcluded,
			&t.PendingDropped, &t.PendingMissingSince,
			&t.TransactionDate, &t.BudgetMonth, &t.UserNotes, &t.IsCleared, &t.CreatedAt,
		); err != nil {
			return nil, err
		}
		t.Origin = Origin(originStr)
		t.Status = Status(statusStr)
		result = append(result, t)
	}
	return result, rows.Err()
}

func (r *pgRepo) Update(ctx context.Context, tx pgx.Tx, t *Transaction) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	if t.CategorizedBy == "" {
		t.CategorizedBy = "MANUAL"
	}
	var budgetMonthStr *string
	if t.BudgetMonth != nil {
		s := t.BudgetMonth.UTC().Format("2006-01-02")
		budgetMonthStr = &s
	}
	tag, err := tx.Exec(ctx, `
		UPDATE transactions
		SET category_id = $3,
		    planned_income_id = $4,
		    merchant_clean = $5,
		    user_notes = $6,
		    status = $7,
		    is_cleared = $8,
		    amount = $9,
		    categorized_by = $10,
		    applied_rule_id = $11,
		    needs_review = $12,
		    review_ignored = $13,
		    budget_month = $14,
		    settled_delta = $15,
		    is_debt_credit_excluded = $16
		WHERE id = $1 AND workspace_id = $2
	`, t.ID, wsID, t.CategoryID, t.PlannedIncomeID, t.MerchantClean, t.UserNotes, string(t.Status), t.IsCleared, t.Amount.Round(2),
		t.CategorizedBy, t.AppliedRuleID, t.NeedsReview, t.ReviewIgnored, budgetMonthStr, t.SettledDelta, t.IsDebtCreditExcluded)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTransactionNotFound
	}
	return nil
}

func (r *pgRepo) IgnoreReviewBefore(ctx context.Context, tx pgx.Tx, beforeMonth time.Time) (int64, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return 0, err
	}
	cutoff := time.Date(beforeMonth.UTC().Year(), beforeMonth.UTC().Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	tag, err := tx.Exec(ctx, `
		UPDATE transactions
		SET review_ignored = TRUE
		WHERE workspace_id = $1
		  AND review_ignored = FALSE
		  AND COALESCE(budget_month, date_trunc('month', transaction_date)::date) < $2::date
	`, wsID, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (r *pgRepo) Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1 AND workspace_id = $2`, id, wsID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTransactionNotFound
	}
	return nil
}

func (r *pgRepo) RecordPendingTombstone(ctx context.Context, tx pgx.Tx, externalTxID, reason string) error {
	externalTxID = strings.TrimSpace(externalTxID)
	if externalTxID == "" {
		return nil
	}
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO pending_external_tombstones (workspace_id, external_transaction_id, reason)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, external_transaction_id) DO NOTHING
	`, wsID, externalTxID, reason)
	return err
}

func (r *pgRepo) DeleteSplitsByParent(ctx context.Context, tx pgx.Tx, parentID uuid.UUID) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		DELETE FROM transactions
		WHERE parent_transaction_id = $1 AND workspace_id = $2
	`, parentID, wsID)
	return err
}

func (r *pgRepo) PropagateParentFieldsToSplits(ctx context.Context, tx pgx.Tx, parent *Transaction) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	var budgetMonthStr *string
	if parent.BudgetMonth != nil {
		s := parent.BudgetMonth.UTC().Format("2006-01-02")
		budgetMonthStr = &s
	}
	_, err = tx.Exec(ctx, `
		UPDATE transactions
		SET merchant_clean = $3,
		    status = $4,
		    is_cleared = $5,
		    review_ignored = $6,
		    budget_month = $7
		WHERE parent_transaction_id = $1 AND workspace_id = $2
	`, parent.ID, wsID, parent.MerchantClean, string(parent.Status), parent.IsCleared, parent.ReviewIgnored, budgetMonthStr)
	return err
}

func (r *pgRepo) ReparentSplits(ctx context.Context, tx pgx.Tx, sourceParentID, targetParentID uuid.UUID, target *Transaction, adjustmentAmount decimal.Decimal) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	var budgetMonthStr *string
	if target.BudgetMonth != nil {
		s := target.BudgetMonth.UTC().Format("2006-01-02")
		budgetMonthStr = &s
	}
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET parent_transaction_id = $2,
		    status = 'POSTED',
		    is_cleared = TRUE,
		    transaction_date = $3,
		    budget_month = COALESCE(budget_month, $4::date),
		    merchant_raw = $5,
		    merchant_clean = COALESCE(NULLIF($6::text, ''), merchant_clean)
		WHERE parent_transaction_id = $1 AND workspace_id = $7
	`, sourceParentID, targetParentID, target.TransactionDate.UTC().Format("2006-01-02"),
		budgetMonthStr, target.MerchantRaw, target.MerchantClean, wsID); err != nil {
		return err
	}

	diff := adjustmentAmount.Round(2)
	if !diff.IsZero() {
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, parent_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date,
				budget_month, user_notes, is_cleared
			)
			SELECT workspace_id, account_id, id, origin, 'POSTED',
			       $3, merchant_raw, merchant_clean, NULL, transaction_date,
			       budget_month, 'Settled amount adjustment', TRUE
			FROM transactions
			WHERE id = $1 AND workspace_id = $2
		`, targetParentID, wsID, diff); err != nil {
			return err
		}
	}
	return nil
}

func (r *pgRepo) listReceiptLinksByTxIDs(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, txIDs []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	out := make(map[uuid.UUID][]uuid.UUID)
	if len(txIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT transaction_id, receipt_id
		FROM transaction_receipt_links
		WHERE workspace_id = $1 AND transaction_id = ANY($2)
		ORDER BY receipt_id ASC
	`, wsID, txIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var txID, recID uuid.UUID
		if sErr := rows.Scan(&txID, &recID); sErr != nil {
			return nil, sErr
		}
		out[txID] = append(out[txID], recID)
	}
	return out, rows.Err()
}

func (r *pgRepo) MigrateReceiptLinks(ctx context.Context, tx pgx.Tx, sourceTxID, targetTxID uuid.UUID) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
		SELECT $1, receipt_id, workspace_id
		FROM transaction_receipt_links
		WHERE transaction_id = $2 AND workspace_id = $3
		ON CONFLICT (transaction_id) DO NOTHING
	`, targetTxID, sourceTxID, wsID); err != nil {
		return err
	}
	// Recalculate status/splits_applied for any receipt whose link to source
	// could not be migrated because target is already linked to a different receipt.
	if _, err := tx.Exec(ctx, `
		WITH unmigrated AS (
			SELECT src.receipt_id
			FROM transaction_receipt_links src
			WHERE src.transaction_id = $2
			  AND src.workspace_id = $3
			  AND NOT EXISTS (
				  SELECT 1 FROM transaction_receipt_links dst
				  WHERE dst.transaction_id = $1
				    AND dst.receipt_id = src.receipt_id
				    AND dst.workspace_id = $3
			  )
		),
		link_counts AS (
			SELECT
				u.receipt_id,
				COUNT(trl.transaction_id) AS remaining_links
			FROM unmigrated u
			LEFT JOIN transaction_receipt_links trl
				ON trl.receipt_id = u.receipt_id
				AND trl.workspace_id = $3
				AND trl.transaction_id <> $2
			GROUP BY u.receipt_id
		)
		UPDATE receipts r
		SET
			status = CASE
				WHEN lc.remaining_links = 0 THEN 'UNMATCHED'::receipt_status
				WHEN lc.remaining_links = 1 AND r.status = 'MATCHED_MULTI' THEN 'MATCHED_SINGLE'::receipt_status
				ELSE r.status
			END,
			splits_applied = CASE
				WHEN lc.remaining_links = 0 THEN FALSE
				ELSE r.splits_applied
			END,
			updated_at = NOW()
		FROM link_counts lc
		WHERE r.id = lc.receipt_id AND r.workspace_id = $3
	`, targetTxID, sourceTxID, wsID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE receipt_line_items
		SET matched_transaction_id = $1
		WHERE matched_transaction_id = $2
		  AND workspace_id = $3
		  AND receipt_id IN (
		      SELECT receipt_id
		      FROM transaction_receipt_links
		      WHERE transaction_id = $1 AND workspace_id = $3
		  )
	`, targetTxID, sourceTxID, wsID)
	return err
}
