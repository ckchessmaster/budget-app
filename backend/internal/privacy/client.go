package privacy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const DefaultBaseURL = "https://api.privacy.com/v1"

var (
	ErrClosedCardNotEditable = errors.New("closed Privacy cards cannot be modified")
	ErrAPIKeyRequired        = errors.New("Privacy API key is required")
)

// APIError represents a non-2xx response from Privacy.com.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("privacy api error (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("privacy api error (%d)", e.StatusCode)
}

// Client talks to Privacy.com REST API v1.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient constructs a Privacy.com API client. Empty baseURL defaults to DefaultBaseURL.
func NewClient(baseURL string, httpClient *http.Client) *Client {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		trimmed = DefaultBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		baseURL:    trimmed,
		httpClient: httpClient,
	}
}

type listCardsResponse struct {
	Data       []RemoteCard `json:"data"`
	Page       int          `json:"page"`
	TotalPages int          `json:"total_pages"`
}

type listTransactionsResponse struct {
	Data       []RemoteTransaction `json:"data"`
	Page       int                 `json:"page"`
	TotalPages int                 `json:"total_pages"`
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, apiKey string, body any, out any) error {
	if strings.TrimSpace(apiKey) == "" {
		return ErrAPIKeyRequired
	}
	endpoint := c.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	var reqBody io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal privacy request: %w", err)
		}
		reqBody = bytes.NewReader(buf)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, reqBody)
	if err != nil {
		return fmt.Errorf("build privacy request: %w", err)
	}
	req.Header.Set("Authorization", "api-key "+strings.TrimSpace(apiKey))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("privacy api request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read privacy response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractPrivacyErrorMessage(raw)
		return &APIError{StatusCode: resp.StatusCode, Message: msg}
	}

	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode privacy response: %w", err)
		}
	}
	return nil
}

func extractPrivacyErrorMessage(raw []byte) string {
	var parsed struct {
		Message string `json:"message"`
		Error   string `json:"error"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &parsed); err == nil {
		for _, s := range []string{parsed.Message, parsed.Error, parsed.Detail} {
			if t := strings.TrimSpace(s); t != "" {
				return t
			}
		}
	}
	return strings.TrimSpace(string(raw))
}

// ValidateAPIKey verifies the supplied key by fetching a single page of size 1.
func (c *Client) ValidateAPIKey(ctx context.Context, apiKey string) error {
	q := url.Values{}
	q.Set("page_size", "1")
	return c.doJSON(ctx, http.MethodGet, "/cards", q, apiKey, nil, &listCardsResponse{})
}

// ListCards fetches all cards across all pages.
func (c *Client) ListCards(ctx context.Context, apiKey string) ([]RemoteCard, error) {
	var all []RemoteCard
	page := 1
	for {
		q := url.Values{}
		q.Set("page", strconv.Itoa(page))
		q.Set("page_size", "100")
		var resp listCardsResponse
		if err := c.doJSON(ctx, http.MethodGet, "/cards", q, apiKey, nil, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		if resp.TotalPages <= 0 || page >= resp.TotalPages || len(resp.Data) == 0 {
			break
		}
		page++
	}
	return all, nil
}

// ListTransactions fetches all transactions across all pages starting at beginDate (YYYY-MM-DD, optional).
func (c *Client) ListTransactions(ctx context.Context, apiKey string, beginDate string) ([]RemoteTransaction, error) {
	var all []RemoteTransaction
	page := 1
	for {
		q := url.Values{}
		q.Set("page", strconv.Itoa(page))
		q.Set("page_size", "100")
		if b := strings.TrimSpace(beginDate); b != "" {
			q.Set("begin", b)
		}
		var resp listTransactionsResponse
		if err := c.doJSON(ctx, http.MethodGet, "/transactions", q, apiKey, nil, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		if resp.TotalPages <= 0 || page >= resp.TotalPages || len(resp.Data) == 0 {
			break
		}
		page++
	}
	return all, nil
}

// CreateCard calls POST /v1/cards and returns the created card.
func (c *Client) CreateCard(ctx context.Context, apiKey string, req CreateRemoteCardRequest) (*RemoteCard, error) {
	req.SpendLimit = FloorWholeDollarCents(req.SpendLimit)
	var card RemoteCard
	if err := c.doJSON(ctx, http.MethodPost, "/cards", nil, apiKey, req, &card); err != nil {
		return nil, err
	}
	return &card, nil
}

// UpdateCard calls PATCH /v1/cards/{card_token}. It enforces whole-dollar spend limits
// and refuses to modify cards whose current state is CLOSED.
func (c *Client) UpdateCard(ctx context.Context, apiKey, cardToken, currentState string, req UpdateRemoteCardRequest) (*RemoteCard, error) {
	if strings.EqualFold(strings.TrimSpace(currentState), CardStateClosed) {
		return nil, ErrClosedCardNotEditable
	}
	if req.SpendLimit != nil {
		floored := FloorWholeDollarCents(*req.SpendLimit)
		req.SpendLimit = &floored
	}
	var card RemoteCard
	path := "/cards/" + url.PathEscape(strings.TrimSpace(cardToken))
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, apiKey, req, &card); err != nil {
		return nil, err
	}
	return &card, nil
}
