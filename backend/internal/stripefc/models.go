package stripefc

import (
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/shopspring/decimal"
)

type SessionResult struct {
	ClientSecret   string `json:"client_secret"`
	PublishableKey string `json:"publishable_key"`
}

type BalanceSnapshot struct {
	LedgerBalance decimal.Decimal `json:"ledger_balance"`
	AsOf          time.Time       `json:"as_of"`
	Currency      string          `json:"currency"`
}

type BalanceRefreshResult struct {
	Status   string           `json:"status"`
	Snapshot *BalanceSnapshot `json:"snapshot,omitempty"`
}

type AccountSnapshot struct {
	ID              string  `json:"id"`
	InstitutionName string  `json:"institution_name"`
	DisplayName     string  `json:"display_name"`
	Last4           *string `json:"last4,omitempty"`
	Category        string  `json:"category"`
	Subcategory     string  `json:"subcategory"`
	Status          string  `json:"status"`
}

type TransactionDTO struct {
	ID                 string `json:"id"`
	AccountID          string `json:"account"`
	Amount             int64  `json:"amount"`
	Currency           string `json:"currency"`
	Description        string `json:"description"`
	Status             string `json:"status"`
	TransactedAt       int64  `json:"transacted_at"`
	PostedAt           int64  `json:"posted_at"`
	TransactionRefresh string `json:"transaction_refresh"`
}

// LedgerAmountFromStripe converts a Stripe Financial Connections transaction amount
// (integer cents: negative = outflow/debit, positive = inflow/credit) into the
// budget-app ledger decimal convention (dollars with 2 decimal places, same sign).
func LedgerAmountFromStripe(amountCents int64) decimal.Decimal {
	return decimal.New(amountCents, -2).Round(2)
}

// LedgerBalanceFromStripe converts a Stripe Financial Connections balance amount
// (integer cents) into the budget-app ledger decimal convention:
//   - cash / asset accounts: positive dollars (+cents/100), negative when overdrawn.
//   - credit / liability accounts: negative dollars (-cents/100) for debt owed,
//     positive when overpaid (negative cents input).
func LedgerBalanceFromStripe(balanceType, category string, currentCents int64) decimal.Decimal {
	bt := strings.ToLower(strings.TrimSpace(balanceType))
	cat := strings.ToLower(strings.TrimSpace(category))
	if bt == "credit" || cat == "credit" {
		return decimal.New(-currentCents, -2).Round(2)
	}
	return decimal.New(currentCents, -2).Round(2)
}

// MapStripeAccountType maps Stripe Financial Connections category/subcategory
// to the budget-app account_type enum.
func MapStripeAccountType(category, subcategory string) account.AccountType {
	cat := strings.ToLower(strings.TrimSpace(category))
	sub := strings.ToLower(strings.TrimSpace(subcategory))

	switch cat {
	case "credit":
		if sub == "line_of_credit" || sub == "mortgage" {
			return account.Loan
		}
		return account.CreditCard
	case "investment":
		return account.Investment
	case "cash":
		if sub == "savings" {
			return account.Savings
		}
		return account.Checking
	default:
		return account.Checking
	}
}

// NormalizeInstitutionName normalizes an institution name for distinct-institution
// quota counting so checking + savings under one bank login count as 1 institution.
func NormalizeInstitutionName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
