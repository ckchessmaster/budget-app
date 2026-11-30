package plaid

import (
	"fmt"
	"strings"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/shopspring/decimal"
)

const PlaidAPIVersion = "2020-09-14"

type LinkTokenUser struct {
	ClientUserID string `json:"client_user_id"`
}

type CreateLinkTokenRequest struct {
	ClientName          string        `json:"client_name"`
	Language            string        `json:"language"`
	CountryCodes        []string      `json:"country_codes"`
	User                LinkTokenUser `json:"user"`
	Products            []string      `json:"products,omitempty"`
	AccessToken         string        `json:"access_token,omitempty"`
	Webhook             string        `json:"webhook,omitempty"`
	EnableMultiItemLink bool          `json:"enable_multi_item_link"`
}

type CreateLinkTokenResponse struct {
	LinkToken  string `json:"link_token"`
	Expiration string `json:"expiration"`
	RequestID  string `json:"request_id"`
}

type ExchangePublicTokenResponse struct {
	AccessToken string `json:"access_token"`
	ItemID      string `json:"item_id"`
	RequestID   string `json:"request_id"`
}

type PlaidBalances struct {
	Current         *float64 `json:"current"`
	Available       *float64 `json:"available"`
	IsoCurrencyCode *string  `json:"iso_currency_code"`
}

type PlaidAccountDTO struct {
	AccountID    string        `json:"account_id"`
	Name         string        `json:"name"`
	OfficialName *string       `json:"official_name"`
	Mask         *string       `json:"mask"`
	Type         string        `json:"type"`
	Subtype      string        `json:"subtype"`
	Balances     PlaidBalances `json:"balances"`
}

type AccountsGetResponse struct {
	Accounts  []PlaidAccountDTO `json:"accounts"`
	RequestID string            `json:"request_id"`
}

type PersonalFinanceCategory struct {
	Primary  string `json:"primary"`
	Detailed string `json:"detailed"`
}

type Counterparty struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type PlaidTransactionDTO struct {
	TransactionID           string                   `json:"transaction_id"`
	AccountID               string                   `json:"account_id"`
	Amount                  float64                  `json:"amount"`
	Date                    string                   `json:"date"`
	AuthorizedDate          *string                  `json:"authorized_date"`
	Name                    string                   `json:"name"`
	MerchantName            *string                  `json:"merchant_name"`
	Pending                 bool                     `json:"pending"`
	PendingTransactionID    *string                  `json:"pending_transaction_id"`
	PersonalFinanceCategory *PersonalFinanceCategory `json:"personal_finance_category"`
	Counterparties          []Counterparty           `json:"counterparties"`
}

type RemovedTransactionDTO struct {
	TransactionID string `json:"transaction_id"`
	AccountID     string `json:"account_id"`
}

type TransactionsSyncResponse struct {
	Added      []PlaidTransactionDTO   `json:"added"`
	Modified   []PlaidTransactionDTO   `json:"modified"`
	Removed    []RemovedTransactionDTO `json:"removed"`
	Accounts   []PlaidAccountDTO       `json:"accounts"`
	NextCursor string                  `json:"next_cursor"`
	HasMore    bool                    `json:"has_more"`
	RequestID  string                  `json:"request_id"`
}

type WebhookJWK struct {
	Alg       string `json:"alg"`
	Crv       string `json:"crv"`
	Kid       string `json:"kid"`
	Kty       string `json:"kty"`
	Use       string `json:"use"`
	X         string `json:"x"`
	Y         string `json:"y"`
	CreatedAt int64  `json:"created_at"`
	ExpiredAt *int64 `json:"expired_at"`
}

type WebhookVerificationKeyResponse struct {
	Key       WebhookJWK `json:"key"`
	RequestID string     `json:"request_id"`
}

// APIError represents an error payload returned by the Plaid REST API.
type APIError struct {
	StatusCode     int    `json:"-"`
	ErrorType      string `json:"error_type"`
	ErrorCode      string `json:"error_code"`
	ErrorMessage   string `json:"error_message"`
	DisplayMessage string `json:"display_message"`
	RequestID      string `json:"request_id"`
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("plaid api error (%d %s/%s): %s", e.StatusCode, e.ErrorType, e.ErrorCode, e.ErrorMessage)
}

func (e *APIError) IsItemLoginRequired() bool {
	return e != nil && strings.EqualFold(e.ErrorCode, "ITEM_LOGIN_REQUIRED")
}

func (e *APIError) IsRateLimitExceeded() bool {
	return e != nil && (e.StatusCode == 429 || strings.EqualFold(e.ErrorType, "RATE_LIMIT_EXCEEDED"))
}

func (e *APIError) IsItemNotFound() bool {
	return e != nil && (strings.EqualFold(e.ErrorCode, "ITEM_NOT_FOUND") || strings.EqualFold(e.ErrorCode, "INVALID_ACCESS_TOKEN"))
}

// LedgerAmountFromPlaid converts a Plaid transaction amount (positive = money out,
// negative = money in) into the budget-app ledger convention (negative = outflow, positive = inflow).
func LedgerAmountFromPlaid(plaidAmount float64) decimal.Decimal {
	return decimal.NewFromFloat(plaidAmount).Neg().Round(2)
}

// LedgerBalanceFromPlaid converts a Plaid current balance into the budget-app account balance
// convention (credit cards & loans carry negative balances when debt is owed).
func LedgerBalanceFromPlaid(acctType account.AccountType, current float64) decimal.Decimal {
	bal := decimal.NewFromFloat(current).Round(2)
	if acctType == account.CreditCard || acctType == account.Loan {
		return bal.Neg()
	}
	return bal
}

// MapPlaidAccountType maps Plaid's type/subtype pair to the budget-app account_type enum.
func MapPlaidAccountType(plaidType, plaidSubtype string) account.AccountType {
	t := strings.ToLower(strings.TrimSpace(plaidType))
	sub := strings.ToLower(strings.TrimSpace(plaidSubtype))
	switch t {
	case "depository":
		switch sub {
		case "savings", "cd", "money market", "hsa":
			return account.Savings
		case "cash management":
			return account.Cash
		default:
			return account.Checking
		}
	case "credit":
		return account.CreditCard
	case "loan":
		return account.Loan
	case "investment", "brokerage":
		return account.Investment
	default:
		return account.Checking
	}
}
