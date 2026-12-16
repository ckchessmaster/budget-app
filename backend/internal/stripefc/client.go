package stripefc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stripe/stripe-go/v82"
	"github.com/stripe/stripe-go/v82/webhook"
)

// Client abstracts Stripe Financial Connections API calls for testing and production.
type Client interface {
	CreateCustomer(ctx context.Context, workspaceID uuid.UUID, name string) (string, error)
	CreateSession(ctx context.Context, stripeCustomerID string) (*SessionResult, error)
	SubscribeTransactions(ctx context.Context, fcaID string) error
	DisconnectAccount(ctx context.Context, fcaID string) error
	UnsubscribeTransactions(ctx context.Context, fcaID string) error
	ListTransactions(ctx context.Context, fcaID string, afterRefreshID string) ([]TransactionDTO, error)
	GetAccountBalance(ctx context.Context, fcaID string) (*BalanceSnapshot, error)
	RefreshBalance(ctx context.Context, fcaID string) (*BalanceRefreshResult, error)
	ConstructWebhookEvent(payload []byte, sigHeader string) (stripe.Event, error)
}

type stripeClient struct {
	sdk *stripe.Client
	cfg Config
}

func NewClient(cfg Config) Client {
	return &stripeClient{
		sdk: stripe.NewClient(cfg.SecretKey),
		cfg: cfg,
	}
}

func (c *stripeClient) CreateCustomer(ctx context.Context, workspaceID uuid.UUID, name string) (string, error) {
	params := &stripe.CustomerCreateParams{
		Name: stripe.String(strings.TrimSpace(name)),
		Metadata: map[string]string{
			"workspace_id": workspaceID.String(),
		},
	}
	cust, err := c.sdk.V1Customers.Create(ctx, params)
	if err != nil {
		return "", fmt.Errorf("stripe create customer: %w", err)
	}
	return cust.ID, nil
}

func (c *stripeClient) CreateSession(ctx context.Context, stripeCustomerID string) (*SessionResult, error) {
	// Request "transactions" and "balances" permissions (never "payment_method" or "ownership").
	params := &stripe.FinancialConnectionsSessionCreateParams{
		AccountHolder: &stripe.FinancialConnectionsSessionCreateAccountHolderParams{
			Type:     stripe.String("customer"),
			Customer: stripe.String(stripeCustomerID),
		},
		Permissions: stripe.StringSlice([]string{"transactions", "balances"}),
		Prefetch:    stripe.StringSlice([]string{"transactions", "balances"}),
	}
	sess, err := c.sdk.V1FinancialConnectionsSessions.Create(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("stripe create financial connections session: %w", err)
	}
	return &SessionResult{
		ClientSecret:   sess.ClientSecret,
		PublishableKey: c.cfg.PublishableKey,
	}, nil
}

func (c *stripeClient) SubscribeTransactions(ctx context.Context, fcaID string) error {
	params := &stripe.FinancialConnectionsAccountSubscribeParams{
		Features: stripe.StringSlice([]string{"transactions"}),
	}
	if _, err := c.sdk.V1FinancialConnectionsAccounts.Subscribe(ctx, fcaID, params); err != nil {
		return fmt.Errorf("stripe subscribe transactions (%s): %w", fcaID, err)
	}
	return nil
}

func (c *stripeClient) DisconnectAccount(ctx context.Context, fcaID string) error {
	if _, err := c.sdk.V1FinancialConnectionsAccounts.Disconnect(ctx, fcaID, nil); err != nil {
		return fmt.Errorf("stripe disconnect account (%s): %w", fcaID, err)
	}
	return nil
}

func (c *stripeClient) UnsubscribeTransactions(ctx context.Context, fcaID string) error {
	params := &stripe.FinancialConnectionsAccountUnsubscribeParams{
		Features: stripe.StringSlice([]string{"transactions"}),
	}
	if _, err := c.sdk.V1FinancialConnectionsAccounts.Unsubscribe(ctx, fcaID, params); err != nil {
		return fmt.Errorf("stripe unsubscribe transactions (%s): %w", fcaID, err)
	}
	return nil
}

func (c *stripeClient) ListTransactions(ctx context.Context, fcaID string, afterRefreshID string) ([]TransactionDTO, error) {
	params := &stripe.FinancialConnectionsTransactionListParams{
		Account: stripe.String(fcaID),
	}
	params.Limit = stripe.Int64(100)
	if trimmed := strings.TrimSpace(afterRefreshID); trimmed != "" {
		params.TransactionRefresh = &stripe.FinancialConnectionsTransactionListTransactionRefreshParams{
			After: stripe.String(trimmed),
		}
	}

	var out []TransactionDTO
	for tx, err := range c.sdk.V1FinancialConnectionsTransactions.List(ctx, params) {
		if err != nil {
			return nil, fmt.Errorf("stripe list transactions (%s): %w", fcaID, err)
		}
		var postedAt int64
		if tx.StatusTransitions != nil {
			postedAt = tx.StatusTransitions.PostedAt
		}
		out = append(out, TransactionDTO{
			ID:                 tx.ID,
			AccountID:          tx.Account,
			Amount:             tx.Amount,
			Currency:           string(tx.Currency),
			Description:        tx.Description,
			Status:             string(tx.Status),
			TransactedAt:       tx.TransactedAt,
			PostedAt:           postedAt,
			TransactionRefresh: tx.TransactionRefresh,
		})
	}
	return out, nil
}

func pickCurrencyCents(m map[string]int64) (string, int64, bool) {
	if len(m) == 0 {
		return "", 0, false
	}
	if v, ok := m["usd"]; ok {
		return "usd", v, true
	}
	for k, v := range m {
		return k, v, true
	}
	return "", 0, false
}

func balanceSnapshotFromAccount(acct *stripe.FinancialConnectionsAccount) *BalanceSnapshot {
	if acct == nil || acct.Balance == nil {
		return nil
	}
	bal := acct.Balance
	asOf := time.Now().UTC()
	if bal.AsOf > 0 {
		asOf = time.Unix(bal.AsOf, 0).UTC()
	}

	balType := string(bal.Type)
	cat := string(acct.Category)

	// For credit accounts, Stripe's Credit.Used is positive for debt owed, so
	// LedgerBalanceFromStripe("credit", ...) negates it to match our ledger convention.
	if (strings.EqualFold(balType, "credit") || strings.EqualFold(cat, "credit")) &&
		bal.Credit != nil {
		if cur, usedCents, ok := pickCurrencyCents(bal.Credit.Used); ok {
			return &BalanceSnapshot{
				LedgerBalance: LedgerBalanceFromStripe("credit", cat, usedCents),
				AsOf:          asOf,
				Currency:      cur,
			}
		}
	}

	// Stripe's Balance.Current is signed from the account holder's perspective
	// (positive = owed to account holder, negative = owed by account holder),
	// which already matches our ledger convention.
	if cur, curCents, ok := pickCurrencyCents(bal.Current); ok {
		return &BalanceSnapshot{
			LedgerBalance: decimal.New(curCents, -2).Round(2),
			AsOf:          asOf,
			Currency:      cur,
		}
	}

	if bal.Cash != nil {
		if cur, availCents, ok := pickCurrencyCents(bal.Cash.Available); ok {
			return &BalanceSnapshot{
				LedgerBalance: LedgerBalanceFromStripe("cash", cat, availCents),
				AsOf:          asOf,
				Currency:      cur,
			}
		}
	}

	return nil
}

func (c *stripeClient) GetAccountBalance(ctx context.Context, fcaID string) (*BalanceSnapshot, error) {
	acct, err := c.sdk.V1FinancialConnectionsAccounts.Retrieve(ctx, fcaID, nil)
	if err != nil {
		return nil, fmt.Errorf("stripe retrieve account balance (%s): %w", fcaID, err)
	}
	return balanceSnapshotFromAccount(acct), nil
}

func (c *stripeClient) RefreshBalance(ctx context.Context, fcaID string) (*BalanceRefreshResult, error) {
	params := &stripe.FinancialConnectionsAccountRefreshParams{
		Features: stripe.StringSlice([]string{"balances"}),
	}
	acct, err := c.sdk.V1FinancialConnectionsAccounts.Refresh(ctx, fcaID, params)
	if err != nil {
		return nil, fmt.Errorf("stripe refresh balance (%s): %w", fcaID, err)
	}

	status := "pending"
	if acct.BalanceRefresh != nil && acct.BalanceRefresh.Status != "" {
		status = string(acct.BalanceRefresh.Status)
	}
	var snap *BalanceSnapshot
	if strings.EqualFold(status, "succeeded") {
		snap = balanceSnapshotFromAccount(acct)
	}
	return &BalanceRefreshResult{
		Status:   status,
		Snapshot: snap,
	}, nil
}

// IsMissingBalancesPermissionError reports whether a Stripe error indicates the
// account was linked without the "balances" permission (e.g., legacy accounts).
func IsMissingBalancesPermissionError(err error) bool {
	if err == nil {
		return false
	}
	var stripeErr *stripe.Error
	if errors.As(err, &stripeErr) {
		msg := strings.ToLower(stripeErr.Msg)
		code := strings.ToLower(string(stripeErr.Code))
		if strings.Contains(msg, "permission") || strings.Contains(code, "permission") {
			return true
		}
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "does not have permission") || strings.Contains(lower, "missing_permission")
}

func (c *stripeClient) ConstructWebhookEvent(payload []byte, sigHeader string) (stripe.Event, error) {
	return webhook.ConstructEventWithOptions(
		payload,
		sigHeader,
		c.cfg.WebhookSecret,
		webhook.ConstructEventOptions{
			IgnoreAPIVersionMismatch: true,
		},
	)
}
