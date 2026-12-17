package account

import (
	"context"
	"errors"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type AccountType string

const (
	Checking   AccountType = "checking"
	Savings    AccountType = "savings"
	Cash       AccountType = "cash"
	CreditCard AccountType = "credit_card"
	Investment AccountType = "investment"
	Crypto     AccountType = "crypto"
	Loan       AccountType = "loan"
)

// IsOnBudgetType returns true for cash and credit card accounts, and false for
// off-budget balance-tracked accounts (investment, crypto, loan).
func IsOnBudgetType(t AccountType) bool {
	return t != Investment && t != Crypto && t != Loan
}

type CCMode string

const (
	PayInFull   CCMode = "PAY_IN_FULL"
	DebtPaydown CCMode = "DEBT_PAYDOWN"
)

var (
	ErrAccountNotFound            = errors.New("account not found")
	ErrInvalidAccountType         = errors.New("invalid account type")
	ErrInvalidCardMode            = errors.New("invalid credit card mode")
	ErrDebtPaydownNonCreditCard   = errors.New("only credit_card accounts can use DEBT_PAYDOWN mode")
	ErrMissingDebtPayoffCat       = errors.New("debt_payoff_category_id is required for DEBT_PAYDOWN mode")
	ErrInvalidDebtPayoffCategory  = errors.New("debt_payoff_category_id not found in workspace")
	ErrInvalidInitialDebtBaseline = errors.New("initial_debt_baseline must be non-negative")
	ErrInvalidStatementDueDay     = errors.New("statement_due_day must be between 1 and 31")
	ErrEmptyAccountName           = errors.New("account name is required")
)

type Account struct {
	ID                    uuid.UUID       `json:"id"`
	WorkspaceID           uuid.UUID       `json:"workspace_id"`
	ExternalAccountID     *string         `json:"external_account_id"`
	SimpleFINLinkedCount  int             `json:"simplefin_linked_count"`
	SimpleFINExternalIDs  []string        `json:"simplefin_external_ids,omitempty"`
	SimpleFINOrgKey       *string         `json:"simplefin_org_key,omitempty"`
	SimpleFINBalanceOnly  bool            `json:"simplefin_balance_only"`
	SyncProvider          string          `json:"sync_provider"`
	PlaidAccountID        *string         `json:"plaid_account_id,omitempty"`
	PlaidInstitutionName  *string         `json:"plaid_institution_name,omitempty"`
	PlaidItemStatus       *string         `json:"plaid_item_status,omitempty"`
	StripeAccountID       *string         `json:"stripe_account_id,omitempty"`
	StripeInstitutionName *string         `json:"stripe_institution_name,omitempty"`
	StripeAccountStatus   *string         `json:"stripe_account_status,omitempty"`
	FeedCutoverDate       *time.Time      `json:"feed_cutover_date,omitempty"`
	Name                  string          `json:"name"`
	Type                  AccountType     `json:"type"`
	CurrentBalance        decimal.Decimal `json:"current_balance"`
	IsOnBudget            bool            `json:"is_on_budget"`
	CardMode              CCMode          `json:"card_mode"`
	InitialDebtBaseline   decimal.Decimal `json:"initial_debt_baseline"`
	APRPercentage         decimal.Decimal `json:"apr_percentage"`
	StatementDueDay       *int            `json:"statement_due_day"`
	DebtPayoffCategoryID  *uuid.UUID      `json:"debt_payoff_category_id"`
	CreatedAt             time.Time       `json:"created_at"`
	UpdatedAt             time.Time       `json:"updated_at"`
}

type Repo interface {
	Create(ctx context.Context, tx pgx.Tx, a *Account) error
	GetByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Account, error)
	ListByWorkspace(ctx context.Context, tx pgx.Tx) ([]Account, error)
	Update(ctx context.Context, tx pgx.Tx, a *Account) error
	Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	AdjustBalance(ctx context.Context, tx pgx.Tx, id uuid.UUID, delta decimal.Decimal) error
}

type pgRepo struct{}

func NewRepo() Repo {
	return &pgRepo{}
}

func resolveWorkspaceID(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
	return db.ActiveWorkspaceID(ctx, tx)
}

func validateDebtPayoffCategory(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, categoryID *uuid.UUID) error {
	if categoryID == nil || *categoryID == uuid.Nil {
		return nil
	}
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM categories WHERE id = $1 AND workspace_id = $2)
	`, *categoryID, workspaceID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrInvalidDebtPayoffCategory
	}
	return nil
}

// ValidateAccount enforces domain invariants for accounts and credit card modes.
func ValidateAccount(a *Account) error {
	if a.Name == "" {
		return ErrEmptyAccountName
	}

	switch a.Type {
	case Checking, Savings, Cash, CreditCard, Investment, Crypto, Loan:
	default:
		return ErrInvalidAccountType
	}

	if a.CardMode == "" {
		a.CardMode = PayInFull
	}

	switch a.CardMode {
	case PayInFull, DebtPaydown:
	default:
		return ErrInvalidCardMode
	}

	if a.CardMode == DebtPaydown {
		if a.Type != CreditCard {
			return ErrDebtPaydownNonCreditCard
		}
		if a.DebtPayoffCategoryID == nil || *a.DebtPayoffCategoryID == uuid.Nil {
			return ErrMissingDebtPayoffCat
		}
	}

	if a.InitialDebtBaseline.IsNegative() {
		return ErrInvalidInitialDebtBaseline
	}

	if a.DebtPayoffCategoryID != nil && *a.DebtPayoffCategoryID == uuid.Nil {
		a.DebtPayoffCategoryID = nil
	}

	// Non-debt account types and PAY_IN_FULL credit cards cannot carry debt-payoff links.
	if (a.Type != CreditCard && a.Type != Loan) || (a.Type == CreditCard && a.CardMode == PayInFull) {
		a.DebtPayoffCategoryID = nil
		a.InitialDebtBaseline = decimal.Zero
	}
	if a.Type != CreditCard {
		a.StatementDueDay = nil
	}

	if a.StatementDueDay != nil && (*a.StatementDueDay < 1 || *a.StatementDueDay > 31) {
		return ErrInvalidStatementDueDay
	}

	// Budget participation is derived strictly from account type: cash & credit accounts
	// are always in-budget; investment, crypto & loan accounts are balance-tracked only.
	a.IsOnBudget = IsOnBudgetType(a.Type)

	return nil
}

func (r *pgRepo) Create(ctx context.Context, tx pgx.Tx, a *Account) error {
	if err := ValidateAccount(a); err != nil {
		return err
	}
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	if a.WorkspaceID == uuid.Nil {
		wsID, err := resolveWorkspaceID(ctx, tx)
		if err != nil {
			return err
		}
		a.WorkspaceID = wsID
	}
	if err := validateDebtPayoffCategory(ctx, tx, a.WorkspaceID, a.DebtPayoffCategoryID); err != nil {
		return err
	}

	a.SyncProvider = resolveSyncProvider(a.ExternalAccountID, a.SimpleFINLinkedCount, a.SimpleFINOrgKey, a.PlaidAccountID, a.StripeAccountID)
	return tx.QueryRow(ctx, `
		INSERT INTO accounts (
			id, workspace_id, external_account_id, name, type, current_balance,
			is_on_budget, card_mode, initial_debt_baseline, apr_percentage,
			statement_due_day, debt_payoff_category_id,
			simplefin_org_key, simplefin_balance_only
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING created_at, updated_at
	`,
		a.ID, a.WorkspaceID, a.ExternalAccountID, a.Name, string(a.Type),
		a.CurrentBalance.Round(2), a.IsOnBudget, string(a.CardMode),
		a.InitialDebtBaseline.Round(2), a.APRPercentage.Round(2),
		a.StatementDueDay, a.DebtPayoffCategoryID,
		a.SimpleFINOrgKey, a.SimpleFINBalanceOnly,
	).Scan(&a.CreatedAt, &a.UpdatedAt)
}

func resolveSyncProvider(extID *string, sfLinkedCount int, sfOrgKey *string, plaidAcctID *string, stripeAcctID *string) string {
	if plaidAcctID != nil && *plaidAcctID != "" {
		return "plaid"
	}
	if stripeAcctID != nil && *stripeAcctID != "" {
		return "stripe"
	}
	if (extID != nil && *extID != "") || sfLinkedCount > 0 || (sfOrgKey != nil && *sfOrgKey != "") {
		return "simplefin"
	}
	return "manual"
}

func (r *pgRepo) GetByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Account, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	var a Account
	var accType, cardMode string
	err = tx.QueryRow(ctx, `
		SELECT a.id, a.workspace_id, a.external_account_id,
		       COALESCE(sf.linked_count, 0), COALESCE(sf.external_ids, ARRAY[]::TEXT[]),
		       a.simplefin_org_key, a.simplefin_balance_only,
		       pa.plaid_account_id, pi.institution_name, pi.status,
		       sa.stripe_account_id, sa.institution_name, sa.status,
		       a.name, a.type, a.current_balance, a.feed_cutover_date,
		       a.is_on_budget, a.card_mode, a.initial_debt_baseline, a.apr_percentage,
		       a.statement_due_day, a.debt_payoff_category_id, a.created_at, a.updated_at
		FROM accounts a
		LEFT JOIN (
			SELECT budget_account_id,
			       COUNT(*)::int AS linked_count,
			       ARRAY_AGG(external_account_id ORDER BY external_account_id) AS external_ids
			FROM simplefin_account_links
			WHERE workspace_id = $2
			GROUP BY budget_account_id
		) sf ON sf.budget_account_id = a.id
		LEFT JOIN plaid_accounts pa ON pa.budget_account_id = a.id AND pa.workspace_id = a.workspace_id
		LEFT JOIN plaid_items pi ON pi.id = pa.plaid_item_id AND pi.status <> 'removed'
		LEFT JOIN stripe_fc_accounts sa ON sa.budget_account_id = a.id AND sa.workspace_id = a.workspace_id AND sa.status <> 'removed'
		WHERE a.id = $1 AND a.workspace_id = $2
	`, id, wsID).Scan(
		&a.ID, &a.WorkspaceID, &a.ExternalAccountID,
		&a.SimpleFINLinkedCount, &a.SimpleFINExternalIDs,
		&a.SimpleFINOrgKey, &a.SimpleFINBalanceOnly,
		&a.PlaidAccountID, &a.PlaidInstitutionName, &a.PlaidItemStatus,
		&a.StripeAccountID, &a.StripeInstitutionName, &a.StripeAccountStatus,
		&a.Name, &accType, &a.CurrentBalance, &a.FeedCutoverDate,
		&a.IsOnBudget, &cardMode, &a.InitialDebtBaseline, &a.APRPercentage,
		&a.StatementDueDay, &a.DebtPayoffCategoryID, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	a.Type = AccountType(accType)
	a.CardMode = CCMode(cardMode)
	if a.PlaidItemStatus == nil {
		a.PlaidAccountID = nil
		a.PlaidInstitutionName = nil
	}
	a.SyncProvider = resolveSyncProvider(a.ExternalAccountID, a.SimpleFINLinkedCount, a.SimpleFINOrgKey, a.PlaidAccountID, a.StripeAccountID)
	return &a, nil
}

func (r *pgRepo) ListByWorkspace(ctx context.Context, tx pgx.Tx) ([]Account, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT a.id, a.workspace_id, a.external_account_id,
		       COALESCE(sf.linked_count, 0), COALESCE(sf.external_ids, ARRAY[]::TEXT[]),
		       a.simplefin_org_key, a.simplefin_balance_only,
		       pa.plaid_account_id, pi.institution_name, pi.status,
		       sa.stripe_account_id, sa.institution_name, sa.status,
		       a.name, a.type, a.current_balance, a.feed_cutover_date,
		       a.is_on_budget, a.card_mode, a.initial_debt_baseline, a.apr_percentage,
		       a.statement_due_day, a.debt_payoff_category_id, a.created_at, a.updated_at
		FROM accounts a
		LEFT JOIN (
			SELECT budget_account_id,
			       COUNT(*)::int AS linked_count,
			       ARRAY_AGG(external_account_id ORDER BY external_account_id) AS external_ids
			FROM simplefin_account_links
			WHERE workspace_id = $1
			GROUP BY budget_account_id
		) sf ON sf.budget_account_id = a.id
		LEFT JOIN plaid_accounts pa ON pa.budget_account_id = a.id AND pa.workspace_id = a.workspace_id
		LEFT JOIN plaid_items pi ON pi.id = pa.plaid_item_id AND pi.status <> 'removed'
		LEFT JOIN stripe_fc_accounts sa ON sa.budget_account_id = a.id AND sa.workspace_id = a.workspace_id AND sa.status <> 'removed'
		WHERE a.workspace_id = $1
		ORDER BY a.type ASC, a.name ASC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var accounts []Account
	for rows.Next() {
		var a Account
		var accType, cardMode string
		if err := rows.Scan(
			&a.ID, &a.WorkspaceID, &a.ExternalAccountID,
			&a.SimpleFINLinkedCount, &a.SimpleFINExternalIDs,
			&a.SimpleFINOrgKey, &a.SimpleFINBalanceOnly,
			&a.PlaidAccountID, &a.PlaidInstitutionName, &a.PlaidItemStatus,
			&a.StripeAccountID, &a.StripeInstitutionName, &a.StripeAccountStatus,
			&a.Name, &accType, &a.CurrentBalance, &a.FeedCutoverDate,
			&a.IsOnBudget, &cardMode, &a.InitialDebtBaseline, &a.APRPercentage,
			&a.StatementDueDay, &a.DebtPayoffCategoryID, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		a.Type = AccountType(accType)
		a.CardMode = CCMode(cardMode)
		if a.PlaidItemStatus == nil {
			a.PlaidAccountID = nil
			a.PlaidInstitutionName = nil
		}
		a.SyncProvider = resolveSyncProvider(a.ExternalAccountID, a.SimpleFINLinkedCount, a.SimpleFINOrgKey, a.PlaidAccountID, a.StripeAccountID)
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}

func (r *pgRepo) Update(ctx context.Context, tx pgx.Tx, a *Account) error {
	if err := ValidateAccount(a); err != nil {
		return err
	}
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	if err := validateDebtPayoffCategory(ctx, tx, wsID, a.DebtPayoffCategoryID); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `
		UPDATE accounts
		SET external_account_id = $3,
		    name = $4,
		    type = $5,
		    current_balance = $6,
		    is_on_budget = $7,
		    card_mode = $8,
		    initial_debt_baseline = $9,
		    apr_percentage = $10,
		    statement_due_day = $11,
		    debt_payoff_category_id = $12,
		    simplefin_org_key = $13,
		    simplefin_balance_only = $14,
		    updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING updated_at
	`,
		a.ID, wsID, a.ExternalAccountID, a.Name, string(a.Type), a.CurrentBalance.Round(2),
		a.IsOnBudget, string(a.CardMode), a.InitialDebtBaseline.Round(2), a.APRPercentage.Round(2),
		a.StatementDueDay, a.DebtPayoffCategoryID, a.SimpleFINOrgKey, a.SimpleFINBalanceOnly,
	).Scan(&a.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAccountNotFound
		}
		return err
	}
	if a.Type != Loan {
		if _, err := tx.Exec(ctx, `
			UPDATE manual_balance_items
			SET linked_loan_account_id = NULL,
			    updated_at = NOW()
			WHERE workspace_id = $1 AND linked_loan_account_id = $2
		`, wsID, a.ID); err != nil {
			return err
		}
	}
	return nil
}

func (r *pgRepo) Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	if err := validateDebtPayoffCategory(ctx, tx, wsID, a.DebtPayoffCategoryID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM accounts WHERE id = $1 AND workspace_id = $2`, id, wsID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrAccountNotFound
	}
	return nil
}

func (r *pgRepo) AdjustBalance(ctx context.Context, tx pgx.Tx, id uuid.UUID, delta decimal.Decimal) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	if err := validateDebtPayoffCategory(ctx, tx, wsID, a.DebtPayoffCategoryID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE accounts
		SET current_balance = current_balance + $3,
		    updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
	`, id, wsID, delta.Round(2))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrAccountNotFound
	}
	return nil
}
