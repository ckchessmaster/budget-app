package stripefc

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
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
	// Only request "transactions" permission (never "payment_method" or "ownership").
	params := &stripe.FinancialConnectionsSessionCreateParams{
		AccountHolder: &stripe.FinancialConnectionsSessionCreateAccountHolderParams{
			Type:     stripe.String("customer"),
			Customer: stripe.String(stripeCustomerID),
		},
		Permissions: stripe.StringSlice([]string{"transactions"}),
		Prefetch:    stripe.StringSlice([]string{"transactions"}),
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
