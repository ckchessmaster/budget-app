package transaction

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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

func effectiveTxMonth(txDate time.Time, budgetMonth *time.Time) time.Time {
	if budgetMonth != nil && !budgetMonth.IsZero() {
		u := budgetMonth.UTC()
		return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	u := txDate.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func isMonthClosedTx(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, ym time.Time) (bool, error) {
	if tx == nil {
		return false, nil
	}
	if wsID == uuid.Nil {
		var err error
		wsID, err = db.ActiveWorkspaceID(ctx, tx)
		if err != nil {
			return false, err
		}
	}
	norm := time.Date(ym.UTC().Year(), ym.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	var closed bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM month_end_rollover_runs
			WHERE workspace_id = $1 AND source_month = $2::date
		)
	`, wsID, norm).Scan(&closed); err != nil {
		return false, err
	}
	return closed, nil
}

// validateDebtCreditEligible rejects a debt-credit marking that is not a positive credit on a
// DEBT_PAYDOWN credit card. The exclusion only makes sense for statement credits / points
// redemptions (or the card-side leg of a debt payment) on a card being paid down; a debit, a
// split child, or a PAY_IN_FULL card must not carry it.
func validateDebtCreditEligible(ctx context.Context, tx pgx.Tx, t *Transaction) error {
	if t.ParentTransactionID != nil || !t.Amount.IsPositive() {
		return ErrInvalidDebtCreditExclusion
	}
	var acctType, cardMode string
	if err := tx.QueryRow(ctx, `
		SELECT a.type::text, COALESCE(a.card_mode::text, '')
		FROM accounts a
		WHERE a.id = $1 AND a.workspace_id = $2
	`, t.AccountID, t.WorkspaceID).Scan(&acctType, &cardMode); err != nil {
		return err
	}
	if acctType != string(account.CreditCard) || cardMode != string(account.DebtPaydown) {
		return ErrInvalidDebtCreditExclusion
	}
	return nil
}

type Service interface {
	CreateTransaction(ctx context.Context, tx pgx.Tx, req CreateSplitTransactionRequest) (*Transaction, error)
	CreateTransactionIdempotent(ctx context.Context, tx pgx.Tx, req CreateSplitTransactionRequest) (*Transaction, bool, error)
	GetTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Transaction, error)
	ListTransactions(ctx context.Context, tx pgx.Tx, filter TransactionFilter) ([]Transaction, int, error)
	UpdateTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID, req UpdateTransactionRequest) (*Transaction, error)
	IgnoreReviewBefore(ctx context.Context, tx pgx.Tx, beforeMonth time.Time) (int64, error)
	ReplaceSplits(ctx context.Context, tx pgx.Tx, id uuid.UUID, req ReplaceSplitsRequest) (*Transaction, error)
	ListMergeCandidates(ctx context.Context, tx pgx.Tx, pendingID uuid.UUID) ([]Transaction, error)
	MergePendingTransaction(ctx context.Context, tx pgx.Tx, pendingID, targetID uuid.UUID) (*Transaction, error)
	ListTransferCandidates(ctx context.Context, tx pgx.Tx, sourceID uuid.UUID) ([]Transaction, error)
	LinkTransfer(ctx context.Context, tx pgx.Tx, sourceID uuid.UUID, counterpartTxID *uuid.UUID, targetAccountID *uuid.UUID) (*Transaction, error)
	UnlinkTransfer(ctx context.Context, tx pgx.Tx, txID uuid.UUID) (*Transaction, error)
	DeleteTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	BulkAction(ctx context.Context, tx pgx.Tx, req BulkTransactionRequest) (BulkTransactionResult, error)
	ListPendingAlerts(ctx context.Context, tx pgx.Tx) ([]PendingAlert, error)
	DismissPendingAlerts(ctx context.Context, tx pgx.Tx, req DismissPendingAlertsRequest) (int64, error)
}

type service struct {
	repo        Repo
	accountRepo account.Repo
}

func NewService(repo Repo, accountRepo account.Repo) Service {
	return &service{
		repo:        repo,
		accountRepo: accountRepo,
	}
}

// ValidateSplits verifies that if splits are provided, their sum matches totalAmount to 2 decimal places.
func ValidateSplits(totalAmount decimal.Decimal, splits []SplitItem) error {
	if len(splits) == 0 {
		return nil
	}
	sum := decimal.Zero
	for _, s := range splits {
		sum = sum.Add(s.Amount.Round(2))
	}
	if !sum.Round(2).Equal(totalAmount.Round(2)) {
		return ErrSplitSumMismatch
	}
	return nil
}

// CreateTransactionIdempotent creates a transaction guarded by req.ClientID, and reports
// whether this call is the one that wrote it.
//
// The boolean is the whole point: a replayed item must not repeat the side effects that
// follow an insert, above all the balance adjustment, so callers need to know whether they
// applied the row or found it already applied. A conflict is success, not an error.
//
// The pre-check is a SELECT rather than ON CONFLICT DO NOTHING because the insert and the
// balance adjustment share one transaction: a statement that swallows the conflict cannot
// also tell the caller to skip the adjustment.
//
// Two concurrent attempts with the same key can both pass the pre-check. One loses on the
// unique index, which aborts its transaction, and the caller retries — where the pre-check
// now finds the row. That is why the 23505 is returned untouched instead of being turned
// into a duplicate report: the row cannot be read from an aborted transaction.
func (s *service) CreateTransactionIdempotent(
	ctx context.Context,
	tx pgx.Tx,
	req CreateSplitTransactionRequest,
) (*Transaction, bool, error) {
	if req.ClientID == "" {
		created, err := s.CreateTransaction(ctx, tx, req)
		if err != nil {
			return nil, false, err
		}
		return created, true, nil
	}

	existing, err := s.repo.GetByClientID(ctx, tx, req.ClientID)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, ErrTransactionNotFound) {
		return nil, false, err
	}

	created, err := s.CreateTransaction(ctx, tx, req)
	if err != nil {
		var pqErr *pgconn.PgError
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			// Lost the race. Retryable on purpose: the retry takes the pre-check.
			return nil, false, fmt.Errorf("%w (client_id %s already applied concurrently)", err, req.ClientID)
		}
		return nil, false, err
	}
	return created, true, nil
}

func (s *service) CreateTransaction(ctx context.Context, tx pgx.Tx, req CreateSplitTransactionRequest) (*Transaction, error) {
	if req.AccountID == uuid.Nil {
		return nil, ErrMissingAccountID
	}
	if req.MerchantRaw == "" {
		return nil, ErrEmptyMerchant
	}
	if err := ValidateSplits(req.TotalAmount, req.Splits); err != nil {
		return nil, err
	}

	txDate := req.TransactionDate
	if txDate.IsZero() {
		txDate = time.Now().UTC()
	}
	if closed, cErr := isMonthClosedTx(ctx, tx, uuid.Nil, effectiveTxMonth(txDate, nil)); cErr != nil {
		return nil, cErr
	} else if closed {
		return nil, ErrMonthClosed
	}

	origin := req.Origin
	if origin == "" {
		origin = OriginManualOffline
	}
	status := req.Status
	if status == "" {
		status = StatusPosted
	}
	isCleared := true
	if req.IsCleared != nil {
		isCleared = *req.IsCleared
	}

	var notesPtr *string
	if req.UserNotes != "" {
		n := req.UserNotes
		notesPtr = &n
	}

	parentCategoryID := req.CategoryID
	parentPlannedIncomeID := req.PlannedIncomeID
	if len(req.Splits) > 0 {
		// Parent row of a split transaction must have category_id = NULL.
		parentCategoryID = nil
		parentPlannedIncomeID = nil
	}

	parent := &Transaction{
		AccountID:       req.AccountID,
		Origin:          origin,
		Status:          status,
		Amount:          req.TotalAmount.Round(2),
		MerchantRaw:     req.MerchantRaw,
		MerchantClean:   req.MerchantClean,
		CategoryID:      parentCategoryID,
		PlannedIncomeID: parentPlannedIncomeID,
		TransactionDate: txDate,
		UserNotes:       notesPtr,
		IsCleared:       isCleared,
	}
	if req.ClientID != "" {
		key := req.ClientID
		parent.ClientID = &key
	}

	if err := s.repo.Create(ctx, tx, parent); err != nil {
		return nil, err
	}

	if len(req.Splits) > 0 {
		parent.Splits = make([]Transaction, 0, len(req.Splits))
		for _, item := range req.Splits {
			var splitNotes *string
			if item.UserNotes != "" {
				n := item.UserNotes
				splitNotes = &n
			}
			var splitCatID, splitIncID *uuid.UUID
			if item.PlannedIncomeID != nil && *item.PlannedIncomeID != uuid.Nil {
				splitIncID = item.PlannedIncomeID
			} else {
				splitCatID = item.CategoryID
			}
			child := Transaction{
				WorkspaceID:         parent.WorkspaceID,
				AccountID:           parent.AccountID,
				ParentTransactionID: &parent.ID,
				Origin:              parent.Origin,
				Status:              parent.Status,
				Amount:              item.Amount.Round(2),
				MerchantRaw:         parent.MerchantRaw,
				MerchantClean:       parent.MerchantClean,
				CategoryID:          splitCatID,
				PlannedIncomeID:     splitIncID,
				TransactionDate:     parent.TransactionDate,
				UserNotes:           splitNotes,
				IsCleared:           parent.IsCleared,
			}
			if err := s.repo.Create(ctx, tx, &child); err != nil {
				return nil, err
			}
			parent.Splits = append(parent.Splits, child)
		}
	}

	if s.accountRepo != nil {
		if err := s.accountRepo.AdjustBalance(ctx, tx, parent.AccountID, parent.Amount); err != nil {
			return nil, err
		}
	}

	return parent, nil
}

func (s *service) GetTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Transaction, error) {
	return s.repo.GetByID(ctx, tx, id)
}

func (s *service) ListTransactions(ctx context.Context, tx pgx.Tx, filter TransactionFilter) ([]Transaction, int, error) {
	return s.repo.List(ctx, tx, filter)
}

func (s *service) UpdateTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID, req UpdateTransactionRequest) (*Transaction, error) {
	existing, err := s.repo.GetByID(ctx, tx, id)
	if err != nil {
		return nil, err
	}

	oldMonth := effectiveTxMonth(existing.TransactionDate, existing.BudgetMonth)
	wasUncategorized := existing.CategoryID == nil && existing.PlannedIncomeID == nil && len(existing.Splits) == 0
	wasNeedsReview := existing.NeedsReview

	hasSplits := len(existing.Splits) > 0
	oldAmount := existing.Amount
	assignmentChanged := false
	if !hasSplits {
		if req.ClearCategory {
			existing.CategoryID = nil
			assignmentChanged = true
		} else if req.CategoryID != nil {
			existing.CategoryID = req.CategoryID
			existing.PlannedIncomeID = nil
			assignmentChanged = true
		}
		if req.ClearPlannedIncome {
			existing.PlannedIncomeID = nil
			assignmentChanged = true
		} else if req.PlannedIncomeID != nil {
			existing.PlannedIncomeID = req.PlannedIncomeID
			existing.CategoryID = nil
			assignmentChanged = true
		}
	}
	if assignmentChanged {
		existing.CategorizedBy = "MANUAL"
		existing.AppliedRuleID = nil
		existing.NeedsReview = false
	} else if req.ApproveReview {
		existing.NeedsReview = false
	}
	if req.MerchantClean != nil {
		existing.MerchantClean = req.MerchantClean
	}
	if req.UserNotes != nil {
		existing.UserNotes = req.UserNotes
	}
	if req.Status != nil {
		existing.Status = *req.Status
	}
	if req.IsCleared != nil {
		existing.IsCleared = *req.IsCleared
	}
	if req.Amount != nil {
		nextAmt := req.Amount.Round(2)
		if hasSplits && !nextAmt.Equal(oldAmount) {
			return nil, ErrCannotSplitTransaction
		}
		existing.Amount = nextAmt
	}
	if req.ClearBudgetMonth {
		existing.BudgetMonth = nil
	} else if req.BudgetMonth != nil {
		raw := *req.BudgetMonth
		var parsed time.Time
		var parseErr error
		if len(raw) == 7 {
			parsed, parseErr = time.Parse("2006-01", raw)
		} else {
			parsed, parseErr = time.Parse("2006-01-02", raw)
		}
		if parseErr != nil {
			return nil, ErrInvalidBudgetMonth
		}
		normalized := time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.UTC)
		existing.BudgetMonth = &normalized
	}
	if req.ReviewIgnored != nil {
		existing.ReviewIgnored = *req.ReviewIgnored
	}
	if req.IsDebtCreditExcluded != nil {
		if *req.IsDebtCreditExcluded {
			if err := validateDebtCreditEligible(ctx, tx, existing); err != nil {
				return nil, err
			}
			// Balance-only debt reduction: it reduces the synced card balance but is
			// not cash that counts toward the monthly category target, so it leaves the
			// budget math, the Paid badge, and To Review.
			existing.CategoryID = nil
			existing.PlannedIncomeID = nil
			existing.CategorizedBy = "MANUAL"
			existing.AppliedRuleID = nil
			existing.NeedsReview = false
			existing.ReviewIgnored = true
			existing.IsDebtCreditExcluded = true
		} else {
			// Undo: restore the row so it can be categorized again (e.g. it turned out
			// to be a merchant refund that belongs to its original spending category).
			existing.IsDebtCreditExcluded = false
			existing.ReviewIgnored = false
		}
	}

	// Assigning a real category or planned income to a previously excluded debt credit means
	// it is no longer a balance-only reduction, so lift the exclusion (and the review ignore)
	// and let it participate in budget math again. Without this, a credit marked as a debt
	// reduction but later categorized would carry a category yet stay excluded from spend.
	if existing.IsDebtCreditExcluded && (existing.CategoryID != nil || existing.PlannedIncomeID != nil) {
		existing.IsDebtCreditExcluded = false
		existing.ReviewIgnored = false
	}

	onlyReviewIgnored := req.ReviewIgnored != nil &&
		req.CategoryID == nil && !req.ClearCategory &&
		req.PlannedIncomeID == nil && !req.ClearPlannedIncome &&
		req.MerchantClean == nil &&
		req.UserNotes == nil &&
		req.Status == nil &&
		req.IsCleared == nil &&
		req.Amount == nil &&
		!req.ApproveReview &&
		req.BudgetMonth == nil && !req.ClearBudgetMonth &&
		req.IsDebtCreditExcluded == nil

	if !onlyReviewIgnored {
		newMonth := effectiveTxMonth(existing.TransactionDate, existing.BudgetMonth)
		oldClosed, cErr := isMonthClosedTx(ctx, tx, existing.WorkspaceID, oldMonth)
		if cErr != nil {
			return nil, cErr
		}
		newClosed, cErr := isMonthClosedTx(ctx, tx, existing.WorkspaceID, newMonth)
		if cErr != nil {
			return nil, cErr
		}
		if newClosed {
			return nil, ErrMonthClosed
		}
		if oldClosed {
			// Allow moving an uncategorized or unreviewed (needs_review) transaction out of a closed month into an open month.
			movingOutOfClosed := !newMonth.Equal(oldMonth) && !newClosed && (wasUncategorized || wasNeedsReview) && existing.Amount.Equal(oldAmount)
			if !movingOutOfClosed {
				return nil, ErrMonthClosed
			}
		}
	}

	if err := s.repo.Update(ctx, tx, existing); err != nil {
		return nil, err
	}
	if hasSplits {
		if err := s.repo.PropagateParentFieldsToSplits(ctx, tx, existing); err != nil {
			return nil, err
		}
	}

	delta := existing.Amount.Sub(oldAmount)
	if !delta.IsZero() && existing.ParentTransactionID == nil && s.accountRepo != nil {
		if err := s.accountRepo.AdjustBalance(ctx, tx, existing.AccountID, delta); err != nil {
			return nil, err
		}
	}

	return existing, nil
}

func (s *service) IgnoreReviewBefore(ctx context.Context, tx pgx.Tx, beforeMonth time.Time) (int64, error) {
	return s.repo.IgnoreReviewBefore(ctx, tx, beforeMonth)
}

// ReplaceSplits replaces the child split rows of a transaction atomically, or unsplits it
// back to a single category/income assignment when req.Splits is empty.
func (s *service) ReplaceSplits(ctx context.Context, tx pgx.Tx, id uuid.UUID, req ReplaceSplitsRequest) (*Transaction, error) {
	parent, err := s.repo.GetByID(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if closed, cErr := isMonthClosedTx(ctx, tx, parent.WorkspaceID, effectiveTxMonth(parent.TransactionDate, parent.BudgetMonth)); cErr != nil {
		return nil, cErr
	} else if closed {
		return nil, ErrMonthClosed
	}
	if parent.ParentTransactionID != nil || parent.IsTransfer || parent.Amount.IsZero() {
		return nil, ErrCannotSplitTransaction
	}
	if s.accountRepo != nil {
		acct, acctErr := s.accountRepo.GetByID(ctx, tx, parent.AccountID)
		if acctErr != nil {
			return nil, acctErr
		}
		if !acct.IsOnBudget {
			return nil, ErrCannotSplitTransaction
		}
	}

	if len(req.Splits) == 0 {
		if err := s.repo.DeleteSplitsByParent(ctx, tx, parent.ID); err != nil {
			return nil, err
		}
		if req.PlannedIncomeID != nil && *req.PlannedIncomeID != uuid.Nil {
			parent.PlannedIncomeID = req.PlannedIncomeID
			parent.CategoryID = nil
		} else if req.CategoryID != nil && *req.CategoryID != uuid.Nil {
			parent.CategoryID = req.CategoryID
			parent.PlannedIncomeID = nil
		} else {
			parent.CategoryID = nil
			parent.PlannedIncomeID = nil
		}
		parent.CategorizedBy = "MANUAL"
		parent.AppliedRuleID = nil
		parent.NeedsReview = false
		if err := s.repo.Update(ctx, tx, parent); err != nil {
			return nil, err
		}
		parent.Splits = nil
		return parent, nil
	}

	if len(req.Splits) < 2 {
		return nil, ErrSplitTooFewItems
	}

	parentSign := parent.Amount.Sign()
	for _, item := range req.Splits {
		amt := item.Amount.Round(2)
		if amt.IsZero() || amt.Sign() != parentSign {
			return nil, ErrSplitSignMismatch
		}
		hasCat := item.CategoryID != nil && *item.CategoryID != uuid.Nil
		hasInc := item.PlannedIncomeID != nil && *item.PlannedIncomeID != uuid.Nil
		if hasCat == hasInc {
			return nil, ErrSplitCategoryRequired
		}
	}

	if err := ValidateSplits(parent.Amount, req.Splits); err != nil {
		return nil, err
	}

	if err := s.repo.DeleteSplitsByParent(ctx, tx, parent.ID); err != nil {
		return nil, err
	}

	parent.CategoryID = nil
	parent.PlannedIncomeID = nil
	parent.CategorizedBy = "MANUAL"
	parent.AppliedRuleID = nil
	parent.NeedsReview = false
	if err := s.repo.Update(ctx, tx, parent); err != nil {
		return nil, err
	}

	parent.Splits = make([]Transaction, 0, len(req.Splits))
	for _, item := range req.Splits {
		var splitNotes *string
		if item.UserNotes != "" {
			n := item.UserNotes
			splitNotes = &n
		}
		var catID, incID *uuid.UUID
		if item.PlannedIncomeID != nil && *item.PlannedIncomeID != uuid.Nil {
			incID = item.PlannedIncomeID
		} else {
			catID = item.CategoryID
		}
		child := Transaction{
			WorkspaceID:         parent.WorkspaceID,
			AccountID:           parent.AccountID,
			ParentTransactionID: &parent.ID,
			Origin:              parent.Origin,
			Status:              parent.Status,
			Amount:              item.Amount.Round(2),
			MerchantRaw:         parent.MerchantRaw,
			MerchantClean:       parent.MerchantClean,
			CategoryID:          catID,
			PlannedIncomeID:     incID,
			ReviewIgnored:       parent.ReviewIgnored,
			TransactionDate:     parent.TransactionDate,
			BudgetMonth:         parent.BudgetMonth,
			UserNotes:           splitNotes,
			IsCleared:           parent.IsCleared,
		}
		if err := s.repo.Create(ctx, tx, &child); err != nil {
			return nil, err
		}
		parent.Splits = append(parent.Splits, child)
	}

	return parent, nil
}

func (s *service) ListMergeCandidates(ctx context.Context, tx pgx.Tx, pendingID uuid.UUID) ([]Transaction, error) {
	pending, err := s.repo.GetByID(ctx, tx, pendingID)
	if err != nil {
		return nil, err
	}
	if pending.Status != StatusPending || pending.ParentTransactionID != nil {
		return nil, ErrInvalidMergeSource
	}
	return s.repo.ListMergeCandidates(ctx, tx, pending)
}

func (s *service) MergePendingTransaction(ctx context.Context, tx pgx.Tx, pendingID, targetID uuid.UUID) (*Transaction, error) {
	source, err := s.repo.GetByID(ctx, tx, pendingID)
	if err != nil {
		return nil, err
	}
	if source.Status != StatusPending || source.ParentTransactionID != nil {
		return nil, ErrInvalidMergeSource
	}

	target, err := s.repo.GetByID(ctx, tx, targetID)
	if err != nil {
		return nil, err
	}
	if target.Status != StatusPosted || target.ParentTransactionID != nil || target.AccountID != source.AccountID || target.ID == source.ID {
		return nil, ErrInvalidMergeTarget
	}

	if !(source.Status == StatusPending && source.PendingDropped) {
		sourceClosed, cErr := isMonthClosedTx(ctx, tx, source.WorkspaceID, effectiveTxMonth(source.TransactionDate, source.BudgetMonth))
		if cErr != nil {
			return nil, cErr
		}
		if sourceClosed {
			return nil, ErrMonthClosed
		}
		targetClosed, cErr := isMonthClosedTx(ctx, tx, target.WorkspaceID, effectiveTxMonth(target.TransactionDate, target.BudgetMonth))
		if cErr != nil {
			return nil, cErr
		}
		if targetClosed {
			return nil, ErrMonthClosed
		}
	}

	targetUncategorized := target.CategoryID == nil && target.PlannedIncomeID == nil && len(target.Splits) == 0
	reparentedSplits := false
	if targetUncategorized {
		if len(source.Splits) > 0 {
			diff := target.Amount.Sub(source.Amount).Round(2)
			if err := s.repo.ReparentSplits(ctx, tx, source.ID, target.ID, target, diff); err != nil {
				return nil, err
			}
			target.CategoryID = nil
			target.PlannedIncomeID = nil
			target.CategorizedBy = "MANUAL"
			target.AppliedRuleID = nil
			target.NeedsReview = false
			reparentedSplits = true
		} else if source.CategoryID != nil || source.PlannedIncomeID != nil {
			target.CategoryID = source.CategoryID
			target.PlannedIncomeID = source.PlannedIncomeID
			if source.CategorizedBy != "" {
				target.CategorizedBy = source.CategorizedBy
			}
			target.AppliedRuleID = source.AppliedRuleID
			target.NeedsReview = source.NeedsReview
		}
	}

	if (target.UserNotes == nil || strings.TrimSpace(*target.UserNotes) == "") &&
		source.UserNotes != nil && strings.TrimSpace(*source.UserNotes) != "" {
		target.UserNotes = source.UserNotes
	}
	if target.BudgetMonth == nil && source.BudgetMonth != nil {
		target.BudgetMonth = source.BudgetMonth
	}
	if target.SettledDelta == nil && !target.Amount.Equal(source.Amount) {
		d := target.Amount.Abs().Sub(source.Amount.Abs()).Round(2)
		if !d.IsZero() {
			target.SettledDelta = &d
		}
	}

	if err := s.repo.Update(ctx, tx, target); err != nil {
		return nil, err
	}
	if len(target.Splits) > 0 || reparentedSplits {
		if err := s.repo.PropagateParentFieldsToSplits(ctx, tx, target); err != nil {
			return nil, err
		}
	}

	if source.Origin == OriginBankFeed && source.ExternalTransactionID != nil {
		if err := s.repo.RecordPendingTombstone(ctx, tx, *source.ExternalTransactionID, "MERGED"); err != nil {
			return nil, err
		}
	}

	if err := s.repo.MigrateReceiptLinks(ctx, tx, source.ID, target.ID); err != nil {
		return nil, err
	}

	// The user resolved this pending row by hand, so any open "dropped" alert is stale.
	if _, err := tx.Exec(ctx, `
		UPDATE pending_unmerged_alerts
		SET dismissed_at = NOW()
		WHERE workspace_id = $1 AND transaction_id = $2
		  AND kind = 'DROPPED' AND dismissed_at IS NULL
	`, source.WorkspaceID, source.ID); err != nil {
		return nil, err
	}

	if err := s.repo.Delete(ctx, tx, source.ID); err != nil {
		return nil, err
	}

	return s.repo.GetByID(ctx, tx, target.ID)
}

func (s *service) DeleteTransaction(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	existing, err := s.repo.GetByID(ctx, tx, id)
	if err != nil {
		return err
	}
	allowDroppedPendingInClosedMonth := existing.Status == StatusPending && existing.PendingDropped
	if !allowDroppedPendingInClosedMonth {
		if closed, cErr := isMonthClosedTx(ctx, tx, existing.WorkspaceID, effectiveTxMonth(existing.TransactionDate, existing.BudgetMonth)); cErr != nil {
			return cErr
		} else if closed {
			return ErrMonthClosed
		}
	}

	if existing.Origin == OriginBankFeed && existing.Status == StatusPending && existing.ExternalTransactionID != nil {
		if err := s.repo.RecordPendingTombstone(ctx, tx, *existing.ExternalTransactionID, "DELETED"); err != nil {
			return err
		}
	}

	// The user deleted this row explicitly, so any open "dropped" alert for it is resolved.
	if _, err := tx.Exec(ctx, `
		UPDATE pending_unmerged_alerts
		SET dismissed_at = NOW()
		WHERE workspace_id = $1 AND transaction_id = $2
		  AND kind = 'DROPPED' AND dismissed_at IS NULL
	`, existing.WorkspaceID, existing.ID); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, tx, id); err != nil {
		return err
	}

	if existing.ParentTransactionID == nil && existing.Origin != OriginBankFeed && s.accountRepo != nil {
		if err := s.accountRepo.AdjustBalance(ctx, tx, existing.AccountID, existing.Amount.Neg()); err != nil {
			return err
		}
	}

	return nil
}

func (s *service) BulkAction(ctx context.Context, tx pgx.Tx, req BulkTransactionRequest) (BulkTransactionResult, error) {
	var res BulkTransactionResult

	if len(req.TransactionIDs) == 0 || len(req.TransactionIDs) > 200 {
		return res, ErrInvalidBulkAction
	}

	seen := make(map[uuid.UUID]bool, len(req.TransactionIDs))
	ids := make([]uuid.UUID, 0, len(req.TransactionIDs))
	for _, id := range req.TransactionIDs {
		if id == uuid.Nil || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return res, ErrInvalidBulkAction
	}

	switch req.Action {
	case BulkActionCategorize:
		if !req.ClearCategory && (req.CategoryID == nil || *req.CategoryID == uuid.Nil) {
			return res, ErrInvalidBulkAction
		}
	case BulkActionSetNote:
		if req.UserNotes == nil {
			return res, ErrInvalidBulkAction
		}
	case BulkActionApproveReview, BulkActionDelete:
	default:
		return res, ErrInvalidBulkAction
	}

	onBudgetCache := make(map[uuid.UUID]bool)
	isAccountOnBudget := func(accountID uuid.UUID) (bool, error) {
		if cached, ok := onBudgetCache[accountID]; ok {
			return cached, nil
		}
		if s.accountRepo != nil {
			acct, err := s.accountRepo.GetByID(ctx, tx, accountID)
			if err != nil {
				return false, err
			}
			onBudgetCache[accountID] = acct.IsOnBudget
			return acct.IsOnBudget, nil
		}
		if tx != nil {
			var onBudget bool
			if err := tx.QueryRow(ctx, `SELECT is_on_budget FROM accounts WHERE id = $1`, accountID).Scan(&onBudget); err != nil {
				return false, err
			}
			onBudgetCache[accountID] = onBudget
			return onBudget, nil
		}
		return true, nil
	}

	for _, id := range ids {
		switch req.Action {
		case BulkActionCategorize:
			existing, err := s.repo.GetByID(ctx, tx, id)
			if err != nil {
				return res, err
			}
			if existing.ParentTransactionID != nil || existing.IsTransfer || len(existing.Splits) > 0 {
				res.Skipped++
				continue
			}
			onBudget, err := isAccountOnBudget(existing.AccountID)
			if err != nil {
				return res, err
			}
			if !onBudget {
				res.Skipped++
				continue
			}
			if _, err := s.UpdateTransaction(ctx, tx, id, UpdateTransactionRequest{
				CategoryID:    req.CategoryID,
				ClearCategory: req.ClearCategory,
			}); err != nil {
				return res, err
			}
			res.Processed++

		case BulkActionSetNote:
			if _, err := s.UpdateTransaction(ctx, tx, id, UpdateTransactionRequest{
				UserNotes: req.UserNotes,
			}); err != nil {
				return res, err
			}
			res.Processed++

		case BulkActionApproveReview:
			existing, err := s.repo.GetByID(ctx, tx, id)
			if err != nil {
				return res, err
			}
			if !existing.NeedsReview || (existing.CategoryID == nil && existing.PlannedIncomeID == nil && len(existing.Splits) == 0) {
				res.Skipped++
				continue
			}
			if _, err := s.UpdateTransaction(ctx, tx, id, UpdateTransactionRequest{
				ApproveReview: true,
			}); err != nil {
				return res, err
			}
			res.Processed++

		case BulkActionDelete:
			if err := s.DeleteTransaction(ctx, tx, id); err != nil {
				return res, err
			}
			res.Processed++
		}
	}

	return res, nil
}

func (s *service) ListTransferCandidates(ctx context.Context, tx pgx.Tx, sourceID uuid.UUID) ([]Transaction, error) {
	source, err := s.repo.GetByID(ctx, tx, sourceID)
	if err != nil {
		return nil, err
	}
	if source.ParentTransactionID != nil || source.IsTransfer {
		return nil, ErrInvalidTransferLink
	}
	return s.repo.ListTransferCandidates(ctx, tx, source)
}

func (s *service) LinkTransfer(
	ctx context.Context,
	tx pgx.Tx,
	sourceID uuid.UUID,
	counterpartTxID *uuid.UUID,
	targetAccountID *uuid.UUID,
) (*Transaction, error) {
	source, err := s.repo.GetByID(ctx, tx, sourceID)
	if err != nil {
		return nil, err
	}
	if source.ParentTransactionID != nil || source.IsTransfer || source.Amount.IsZero() {
		return nil, ErrInvalidTransferLink
	}
	if closed, cErr := isMonthClosedTx(ctx, tx, source.WorkspaceID, effectiveTxMonth(source.TransactionDate, source.BudgetMonth)); cErr != nil {
		return nil, cErr
	} else if closed {
		return nil, ErrMonthClosed
	}

	var srcOnBudget bool
	if err := tx.QueryRow(ctx, `SELECT is_on_budget FROM accounts WHERE id = $1 AND workspace_id = $2`,
		source.AccountID, source.WorkspaceID).Scan(&srcOnBudget); err != nil {
		return nil, err
	}
	if !srcOnBudget {
		return nil, ErrInvalidTransferLink
	}

	var linkTargetID uuid.UUID
	if counterpartTxID != nil && *counterpartTxID != uuid.Nil {
		other, err := s.repo.GetByID(ctx, tx, *counterpartTxID)
		if err != nil {
			return nil, err
		}
		if other.ParentTransactionID != nil || other.IsTransfer || other.ID == source.ID || other.AccountID == source.AccountID {
			return nil, ErrInvalidTransferLink
		}
		if !source.Amount.Add(other.Amount).IsZero() {
			return nil, ErrInvalidTransferLink
		}
		if closed, cErr := isMonthClosedTx(ctx, tx, other.WorkspaceID, effectiveTxMonth(other.TransactionDate, other.BudgetMonth)); cErr != nil {
			return nil, cErr
		} else if closed {
			return nil, ErrMonthClosed
		}
		var otherOnBudget bool
		if err := tx.QueryRow(ctx, `SELECT is_on_budget FROM accounts WHERE id = $1 AND workspace_id = $2`,
			other.AccountID, other.WorkspaceID).Scan(&otherOnBudget); err != nil {
			return nil, err
		}
		if !otherOnBudget {
			return nil, ErrInvalidTransferLink
		}
		linkTargetID = other.ID
	} else if targetAccountID != nil && *targetAccountID != uuid.Nil {
		if *targetAccountID == source.AccountID {
			return nil, ErrInvalidTransferLink
		}
		var dstOnBudget bool
		var srcAcctName string
		if err := tx.QueryRow(ctx, `SELECT is_on_budget FROM accounts WHERE id = $1 AND workspace_id = $2`,
			*targetAccountID, source.WorkspaceID).Scan(&dstOnBudget); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrInvalidTransferLink
			}
			return nil, err
		}
		if !dstOnBudget {
			return nil, ErrInvalidTransferLink
		}
		_ = tx.QueryRow(ctx, `SELECT name FROM accounts WHERE id = $1 AND workspace_id = $2`,
			source.AccountID, source.WorkspaceID).Scan(&srcAcctName)

		syntheticID := uuid.New()
		merchantRaw := "Transfer from " + srcAcctName
		if source.Amount.IsPositive() {
			merchantRaw = "Transfer to " + srcAcctName
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, origin, status, amount,
				merchant_raw, merchant_clean, category_id, transaction_date,
				is_cleared, needs_review, is_synthetic_transfer
			)
			VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', $4, $5, $5, NULL, $6, TRUE, FALSE, TRUE)
		`, syntheticID, source.WorkspaceID, *targetAccountID, source.Amount.Neg().Round(2),
			merchantRaw, source.TransactionDate.UTC().Format("2006-01-02")); err != nil {
			return nil, err
		}
		linkTargetID = syntheticID
	} else {
		return nil, ErrInvalidTransferLink
	}

	// Debt-paydown parity: when the user manually pairs a bank outflow with a DEBT_PAYDOWN
	// card inflow, treat it like a loan payment (categorize the outflow to the card's debt
	// payoff category, neutralize the inflow as a balance-only credit) instead of an internal
	// transfer, matching what DetectAndLinkTransfersActivity does automatically.
	if counterpartTxID != nil && *counterpartTxID != uuid.Nil {
		handled, hErr := s.applyDebtPaydownPaymentIfPair(ctx, tx, source, linkTargetID)
		if hErr != nil {
			return nil, hErr
		}
		if handled {
			return s.repo.GetByID(ctx, tx, source.ID)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET transfer_linked_transaction_id = $2,
		    category_id = NULL,
		    planned_income_id = NULL,
		    needs_review = FALSE
		WHERE id = $1 AND workspace_id = $3
	`, source.ID, linkTargetID, source.WorkspaceID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET transfer_linked_transaction_id = $2,
		    category_id = NULL,
		    planned_income_id = NULL,
		    needs_review = FALSE
		WHERE id = $1 AND workspace_id = $3
	`, linkTargetID, source.ID, source.WorkspaceID); err != nil {
		return nil, err
	}

	return s.repo.GetByID(ctx, tx, source.ID)
}

// applyDebtPaydownPaymentIfPair handles the manual-link case where the user pairs a bank
// outflow with a DEBT_PAYDOWN card inflow. It mirrors the debt-payment treatment applied by
// DetectAndLinkTransfersActivity so manual linking matches auto-detection: the outflow is
// categorized to the card's debt payoff category (is_transfer stays FALSE, like a loan payment)
// and the inflow is neutralized as a balance-only credit excluded from budget math and review.
//
// It returns handled=false when the pair is an ordinary transfer (e.g. PAY_IN_FULL card,
// checking<->savings, or a card-to-card pair), in which case the caller links it as a transfer.
func (s *service) applyDebtPaydownPaymentIfPair(ctx context.Context, tx pgx.Tx, source *Transaction, counterpartID uuid.UUID) (bool, error) {
	other, err := s.repo.GetByID(ctx, tx, counterpartID)
	if err != nil {
		return false, err
	}
	// One leg must be the outflow (negative) and the other the inflow (positive); LinkTransfer
	// already verified the amounts offset, so the signs are opposite by construction.
	outflow, inflow := source, other
	if inflow.Amount.IsNegative() {
		outflow, inflow = other, source
	}
	if !outflow.Amount.IsNegative() || !inflow.Amount.IsPositive() {
		return false, nil
	}

	var inflowType, inflowCardMode string
	var inflowDebtCat *uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT a.type::text, COALESCE(a.card_mode::text, ''), a.debt_payoff_category_id
		FROM accounts a WHERE a.id = $1 AND a.workspace_id = $2
	`, inflow.AccountID, inflow.WorkspaceID).Scan(&inflowType, &inflowCardMode, &inflowDebtCat); err != nil {
		return false, err
	}
	if inflowType != string(account.CreditCard) || inflowCardMode != string(account.DebtPaydown) || inflowDebtCat == nil {
		return false, nil
	}
	var outflowType string
	if err := tx.QueryRow(ctx, `
		SELECT a.type::text FROM accounts a WHERE a.id = $1 AND a.workspace_id = $2
	`, outflow.AccountID, outflow.WorkspaceID).Scan(&outflowType); err != nil {
		return false, err
	}
	if outflowType == string(account.CreditCard) {
		return false, nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET category_id = $2,
		    planned_income_id = NULL,
		    needs_review = FALSE,
		    categorized_by = 'MANUAL'
		WHERE id = $1 AND workspace_id = $3
	`, outflow.ID, *inflowDebtCat, outflow.WorkspaceID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET category_id = NULL,
		    planned_income_id = NULL,
		    needs_review = FALSE,
		    review_ignored = TRUE,
		    is_debt_credit_excluded = TRUE
		WHERE id = $1 AND workspace_id = $2
	`, inflow.ID, inflow.WorkspaceID); err != nil {
		return false, err
	}
	return true, nil
}

func (s *service) UnlinkTransfer(ctx context.Context, tx pgx.Tx, txID uuid.UUID) (*Transaction, error) {
	source, err := s.repo.GetByID(ctx, tx, txID)
	if err != nil {
		return nil, err
	}
	if source.TransferLinkedTransactionID == nil {
		return source, nil
	}
	if closed, cErr := isMonthClosedTx(ctx, tx, source.WorkspaceID, effectiveTxMonth(source.TransactionDate, source.BudgetMonth)); cErr != nil {
		return nil, cErr
	} else if closed {
		return nil, ErrMonthClosed
	}

	counterpartID := *source.TransferLinkedTransactionID
	var counterpartSynthetic bool
	_ = tx.QueryRow(ctx, `
		SELECT is_synthetic_transfer FROM transactions WHERE id = $1 AND workspace_id = $2
	`, counterpartID, source.WorkspaceID).Scan(&counterpartSynthetic)

	if _, err := tx.Exec(ctx, `
		UPDATE transactions SET transfer_linked_transaction_id = NULL WHERE id = $1 AND workspace_id = $2
	`, source.ID, source.WorkspaceID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE transactions SET transfer_linked_transaction_id = NULL WHERE id = $1 AND workspace_id = $2
	`, counterpartID, source.WorkspaceID); err != nil {
		return nil, err
	}
	if counterpartSynthetic {
		if _, err := tx.Exec(ctx, `
			DELETE FROM transactions WHERE id = $1 AND workspace_id = $2 AND is_synthetic_transfer = TRUE
		`, counterpartID, source.WorkspaceID); err != nil {
			return nil, err
		}
	}

	return s.repo.GetByID(ctx, tx, source.ID)
}

// ListPendingAlerts returns the workspace's undismissed pending_unmerged_alerts rows, newest
// first, joined with the account name for display.
func (s *service) ListPendingAlerts(ctx context.Context, tx pgx.Tx) ([]PendingAlert, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT a.id, a.account_id, COALESCE(acc.name, ''), a.transaction_id,
		       a.provider, a.kind, a.merchant_name, a.amount, a.transaction_date,
		       a.created_at, a.notified_at
		FROM pending_unmerged_alerts a
		LEFT JOIN accounts acc ON acc.id = a.account_id AND acc.workspace_id = a.workspace_id
		WHERE a.workspace_id = $1 AND a.dismissed_at IS NULL
		ORDER BY a.created_at DESC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingAlert
	for rows.Next() {
		var p PendingAlert
		if err := rows.Scan(
			&p.ID, &p.AccountID, &p.AccountName, &p.TransactionID,
			&p.Provider, &p.Kind, &p.MerchantName, &p.Amount, &p.TransactionDate,
			&p.CreatedAt, &p.NotifiedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DismissPendingAlerts closes one alert by ID, or every active alert when req.DismissAll is set,
// and reports how many rows it dismissed.
func (s *service) DismissPendingAlerts(ctx context.Context, tx pgx.Tx, req DismissPendingAlertsRequest) (int64, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return 0, err
	}
	if req.DismissAll {
		tag, err := tx.Exec(ctx, `
			UPDATE pending_unmerged_alerts
			SET dismissed_at = NOW()
			WHERE workspace_id = $1 AND dismissed_at IS NULL
		`, wsID)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	}
	if req.ID == uuid.Nil {
		return 0, ErrInvalidAlertDismissal
	}
	tag, err := tx.Exec(ctx, `
		UPDATE pending_unmerged_alerts
		SET dismissed_at = NOW()
		WHERE workspace_id = $1 AND id = $2 AND dismissed_at IS NULL
	`, wsID, req.ID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
