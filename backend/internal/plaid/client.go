package plaid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client defines the outbound HTTP operations against the Plaid REST API.
type Client interface {
	CreateLinkToken(ctx context.Context, req CreateLinkTokenRequest) (*CreateLinkTokenResponse, error)
	ExchangePublicToken(ctx context.Context, publicToken string) (*ExchangePublicTokenResponse, error)
	GetAccounts(ctx context.Context, accessToken string) (*AccountsGetResponse, error)
	TransactionsSync(ctx context.Context, accessToken, cursor string) (*TransactionsSyncResponse, error)
	RemoveItem(ctx context.Context, accessToken string) error
	GetWebhookVerificationKey(ctx context.Context, keyID string) (*WebhookVerificationKeyResponse, error)
}

type httpClient struct {
	cfg  Config
	http *http.Client
}

// NewClient constructs a Plaid REST client using the given Config and optional *http.Client.
func NewClient(cfg Config, hc *http.Client) Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &httpClient{cfg: cfg, http: hc}
}

func (c *httpClient) post(ctx context.Context, path string, payload map[string]any, out any) error {
	if !c.cfg.Enabled {
		return errors.New("plaid client is disabled")
	}
	body := make(map[string]any, len(payload)+2)
	for k, v := range payload {
		body[k] = v
	}
	body["client_id"] = c.cfg.ClientID
	body["secret"] = c.cfg.Secret

	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal plaid request %s: %w", path, err)
	}

	url := strings.TrimRight(c.cfg.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("build plaid request %s: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Plaid-Version", PlaidAPIVersion)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("plaid request %s failed: %w", path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read plaid response %s: %w", path, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr APIError
		if jsonErr := json.Unmarshal(raw, &apiErr); jsonErr == nil && (apiErr.ErrorCode != "" || apiErr.ErrorMessage != "") {
			apiErr.StatusCode = resp.StatusCode
			return &apiErr
		}
		return fmt.Errorf("plaid %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode plaid response %s: %w", path, err)
		}
	}
	return nil
}

func (c *httpClient) CreateLinkToken(ctx context.Context, req CreateLinkTokenRequest) (*CreateLinkTokenResponse, error) {
	payload := map[string]any{
		"client_name":            req.ClientName,
		"language":               req.Language,
		"country_codes":          req.CountryCodes,
		"user":                   req.User,
		"enable_multi_item_link": false,
	}
	if req.AccessToken != "" {
		payload["access_token"] = req.AccessToken
	} else if len(req.Products) > 0 {
		payload["products"] = req.Products
	}
	if req.Webhook != "" {
		payload["webhook"] = req.Webhook
	}

	var out CreateLinkTokenResponse
	if err := c.post(ctx, "/link/token/create", payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) ExchangePublicToken(ctx context.Context, publicToken string) (*ExchangePublicTokenResponse, error) {
	var out ExchangePublicTokenResponse
	if err := c.post(ctx, "/item/public_token/exchange", map[string]any{
		"public_token": publicToken,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) GetAccounts(ctx context.Context, accessToken string) (*AccountsGetResponse, error) {
	var out AccountsGetResponse
	if err := c.post(ctx, "/accounts/get", map[string]any{
		"access_token": accessToken,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) TransactionsSync(ctx context.Context, accessToken, cursor string) (*TransactionsSyncResponse, error) {
	payload := map[string]any{
		"access_token": accessToken,
		"count":        500,
	}
	if cursor != "" {
		payload["cursor"] = cursor
	}
	var out TransactionsSyncResponse
	if err := c.post(ctx, "/transactions/sync", payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) RemoveItem(ctx context.Context, accessToken string) error {
	return c.post(ctx, "/item/remove", map[string]any{
		"access_token": accessToken,
	}, nil)
}

func (c *httpClient) GetWebhookVerificationKey(ctx context.Context, keyID string) (*WebhookVerificationKeyResponse, error) {
	var out WebhookVerificationKeyResponse
	if err := c.post(ctx, "/webhook_verification_key/get", map[string]any{
		"key_id": keyID,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
