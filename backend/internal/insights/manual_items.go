package insights

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func normalizeManualItemName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > 150 {
		return "", ErrInvalidManualItemName
	}
	return trimmed, nil
}

func validateWorkspaceLoanAccount(ctx context.Context, tx pgx.Tx, wsID, accountID uuid.UUID) error {
	var acctType string
	err := tx.QueryRow(ctx, `
		SELECT type::text
		FROM accounts
		WHERE id = $1 AND workspace_id = $2
	`, accountID, wsID).Scan(&acctType)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidLinkedLoan
		}
		return fmt.Errorf("failed to verify linked loan account: %w", err)
	}
	if acctType != "loan" {
		return ErrInvalidLinkedLoan
	}
	return nil
}

// ListManualItems returns all manual balance sheet assets and liabilities for the active workspace.
func ListManualItems(ctx context.Context, tx pgx.Tx) ([]ManualBalanceItem, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, workspace_id, name, category, current_value,
		       linked_loan_account_id, last_valued_at, created_at, updated_at
		FROM manual_balance_items
		WHERE workspace_id = $1
		ORDER BY category ASC, name ASC, created_at ASC
	`, wsID)
	if err != nil {
		return nil, fmt.Errorf("failed to list manual balance items: %w", err)
	}
	defer rows.Close()

	items := make([]ManualBalanceItem, 0)
	for rows.Next() {
		var item ManualBalanceItem
		var rawCat string
		if err := rows.Scan(
			&item.ID,
			&item.WorkspaceID,
			&item.Name,
			&rawCat,
			&item.CurrentValue,
			&item.LinkedLoanAccountID,
			&item.LastValuedAt,
			&item.CreatedAt,
			&item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan manual balance item: %w", err)
		}
		item.Category = ManualBalanceCategory(rawCat)
		item.CurrentValue = item.CurrentValue.Round(2)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating manual balance items: %w", err)
	}
	return items, nil
}

// CreateManualItem validates and persists a new manual asset or liability item for the active workspace.
func CreateManualItem(ctx context.Context, tx pgx.Tx, req CreateManualItemRequest, now time.Time) (*ManualBalanceItem, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	name, err := normalizeManualItemName(req.Name)
	if err != nil {
		return nil, err
	}
	if !req.Category.IsValid() {
		return nil, ErrInvalidManualCategory
	}
	if req.CurrentValue.IsNegative() {
		return nil, ErrNegativeManualValue
	}

	var linkedLoanID *uuid.UUID
	if req.LinkedLoanAccountID != nil && *req.LinkedLoanAccountID != uuid.Nil {
		if !req.Category.IsAsset() {
			return nil, ErrLiabilityCannotLinkLoan
		}
		if err := validateWorkspaceLoanAccount(ctx, tx, wsID, *req.LinkedLoanAccountID); err != nil {
			return nil, err
		}
		cp := *req.LinkedLoanAccountID
		linkedLoanID = &cp
	}

	u := now.UTC()
	item := &ManualBalanceItem{
		ID:                  uuid.New(),
		WorkspaceID:         wsID,
		Name:                name,
		Category:            req.Category,
		CurrentValue:        req.CurrentValue.Round(2),
		LinkedLoanAccountID: linkedLoanID,
		LastValuedAt:        u,
		CreatedAt:           u,
		UpdatedAt:           u,
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO manual_balance_items (
			id, workspace_id, name, category, current_value,
			linked_loan_account_id, last_valued_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING last_valued_at, created_at, updated_at
	`,
		item.ID, item.WorkspaceID, item.Name, string(item.Category), item.CurrentValue,
		item.LinkedLoanAccountID, item.LastValuedAt, item.CreatedAt, item.UpdatedAt,
	).Scan(&item.LastValuedAt, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrLoanAlreadyLinked
		}
		return nil, fmt.Errorf("failed to insert manual balance item: %w", err)
	}

	return item, nil
}

// UpdateManualItem updates an existing manual balance item and refreshes last_valued_at
// whenever current_value changes or confirm_valuation is requested.
func UpdateManualItem(ctx context.Context, tx pgx.Tx, id uuid.UUID, req UpdateManualItemRequest, now time.Time) (*ManualBalanceItem, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	var existing ManualBalanceItem
	var rawCat string
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, name, category, current_value,
		       linked_loan_account_id, last_valued_at, created_at, updated_at
		FROM manual_balance_items
		WHERE id = $1 AND workspace_id = $2
	`, id, wsID).Scan(
		&existing.ID,
		&existing.WorkspaceID,
		&existing.Name,
		&rawCat,
		&existing.CurrentValue,
		&existing.LinkedLoanAccountID,
		&existing.LastValuedAt,
		&existing.CreatedAt,
		&existing.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrManualItemNotFound
		}
		return nil, fmt.Errorf("failed to load manual balance item: %w", err)
	}
	existing.Category = ManualBalanceCategory(rawCat)
	existing.CurrentValue = existing.CurrentValue.Round(2)

	if req.Name != nil {
		name, err := normalizeManualItemName(*req.Name)
		if err != nil {
			return nil, err
		}
		existing.Name = name
	}

	if req.Category != nil {
		if !req.Category.IsValid() {
			return nil, ErrInvalidManualCategory
		}
		existing.Category = *req.Category
	}

	refreshValuation := req.ConfirmValuation
	if req.CurrentValue != nil {
		if req.CurrentValue.IsNegative() {
			return nil, ErrNegativeManualValue
		}
		existing.CurrentValue = req.CurrentValue.Round(2)
		refreshValuation = true
	}

	if req.ClearLinkedLoan {
		existing.LinkedLoanAccountID = nil
	} else if req.LinkedLoanAccountID != nil {
		if *req.LinkedLoanAccountID == uuid.Nil {
			existing.LinkedLoanAccountID = nil
		} else {
			cp := *req.LinkedLoanAccountID
			existing.LinkedLoanAccountID = &cp
		}
	}

	if existing.LinkedLoanAccountID != nil {
		if !existing.Category.IsAsset() {
			return nil, ErrLiabilityCannotLinkLoan
		}
		if err := validateWorkspaceLoanAccount(ctx, tx, wsID, *existing.LinkedLoanAccountID); err != nil {
			return nil, err
		}
	}

	u := now.UTC()
	if refreshValuation {
		existing.LastValuedAt = u
	}
	existing.UpdatedAt = u

	err = tx.QueryRow(ctx, `
		UPDATE manual_balance_items
		SET name = $3,
		    category = $4,
		    current_value = $5,
		    linked_loan_account_id = $6,
		    last_valued_at = $7,
		    updated_at = $8
		WHERE id = $1 AND workspace_id = $2
		RETURNING last_valued_at, updated_at
	`,
		existing.ID, wsID, existing.Name, string(existing.Category),
		existing.CurrentValue, existing.LinkedLoanAccountID,
		existing.LastValuedAt, existing.UpdatedAt,
	).Scan(&existing.LastValuedAt, &existing.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrLoanAlreadyLinked
		}
		return nil, fmt.Errorf("failed to update manual balance item: %w", err)
	}

	return &existing, nil
}

// DeleteManualItem removes a manual balance item from the active workspace.
func DeleteManualItem(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}

	tag, err := tx.Exec(ctx, `
		DELETE FROM manual_balance_items
		WHERE id = $1 AND workspace_id = $2
	`, id, wsID)
	if err != nil {
		return fmt.Errorf("failed to delete manual balance item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrManualItemNotFound
	}
	return nil
}

func computeDaysSinceValued(lastValuedAt, now time.Time) (int, bool) {
	days := int(now.UTC().Sub(lastValuedAt.UTC()).Hours() / 24)
	if days < 0 {
		days = 0
	}
	return days, days > StaleValuationDays
}

// keep decimal imported cleanly when used across helpers
var _ = decimal.Zero
