package simplefin

import (
	"context"
	"encoding/base64"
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

var (
	ErrInvalidSetupToken = errors.New("invalid simplefin setup token")
	ErrInvalidAccessURL  = errors.New("invalid simplefin access URL")
)

type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("simplefin rate limited; retry after %s", e.RetryAfter)
}

// TerminalStatusError is a claim response the bank will keep answering the same way.
//
// A SimpleFIN claim token is single-use, so a 4xx on the claim endpoint means the token is
// malformed, expired or already spent. Re-sending it cannot succeed, and every attempt is
// another request to a provider that has already said no, so callers must treat this as
// terminal rather than retryable.
type TerminalStatusError struct {
	StatusCode int
	Operation  string
	Message    string
}

func (e *TerminalStatusError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("simplefin %s rejected the request (%d): %s", e.Operation, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("simplefin %s rejected the request (%d)", e.Operation, e.StatusCode)
}

type AuthError struct {
	StatusCode int
	Message    string
}

func (e *AuthError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("simplefin auth error (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("simplefin auth error (%d)", e.StatusCode)
}

var ErrRateLimited = &RateLimitError{RetryAfter: 60 * time.Second}

type Client interface {
	ClaimSetupToken(ctx context.Context, setupToken string) (accessURL string, err error)
	FetchData(ctx context.Context, accessURL string, startDate time.Time) (*DataResponse, error)
	Probe(ctx context.Context, accessURL string, opts ProbeOptions) (*ProbeResponse, error)
}

type httpClient struct {
	http *http.Client
}

const (
	defaultHTTPTimeout    = 90 * time.Second
	maxProbeDecodeBytes   = 4 << 20   // 4 MiB cap on decoded bridge response
	maxProbeRawBodyBytes  = 256 << 10 // 256 KiB cap on raw body persisted in workflow result
)

func NewClient(hc *http.Client) Client {
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &httpClient{http: hc}
}

func (c *httpClient) ClaimSetupToken(ctx context.Context, setupToken string) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(setupToken))
	if err != nil {
		return "", ErrInvalidSetupToken
	}
	claimURL := strings.TrimSpace(string(decoded))
	parsed, err := url.Parse(claimURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", ErrInvalidSetupToken
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, claimURL, nil)
	if err != nil {
		return "", fmt.Errorf("failed to build claim request: %w", err)
	}
	req.Header.Set("Content-Length", "0")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("simplefin claim request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return "", parseRateLimitError(resp)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", &AuthError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(body))}
	}
	// Any other 4xx on a claim is terminal for the reasons on TerminalStatusError. 5xx is
	// deliberately left retryable: the token is still good and the bank is having a moment.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", &TerminalStatusError{
			StatusCode: resp.StatusCode,
			Operation:  "claim",
			Message:    strings.TrimSpace(string(body)),
		}
	}
	if resp.StatusCode < 200 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("simplefin claim returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", fmt.Errorf("failed to read claim response: %w", err)
	}
	accessURL := strings.TrimSpace(string(body))
	if accessURL == "" {
		return "", ErrInvalidAccessURL
	}
	return accessURL, nil
}

func (c *httpClient) FetchData(ctx context.Context, accessURL string, startDate time.Time) (*DataResponse, error) {
	parsed, err := url.Parse(strings.TrimSpace(accessURL))
	if err != nil || parsed.User == nil {
		return nil, ErrInvalidAccessURL
	}

	username := parsed.User.Username()
	password, _ := parsed.User.Password()

	// Strip userinfo from URL and set Basic Auth header explicitly.
	cleanURL := *parsed
	cleanURL.User = nil
	cleanURL.Path = strings.TrimRight(cleanURL.Path, "/") + "/accounts"

	q := cleanURL.Query()
	if !startDate.IsZero() {
		q.Set("start-date", strconv.FormatInt(startDate.Unix(), 10))
	}
	// SimpleFIN omits pending transactions unless pending=1 is explicitly requested.
	q.Set("pending", "1")
	cleanURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanURL.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build fetch request: %w", err)
	}
	req.SetBasicAuth(username, password)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("simplefin fetch failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, parseRateLimitError(resp)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, &AuthError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(body))}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("simplefin fetch returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var data DataResponse
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to decode simplefin response: %w", err)
	}

	// Flatten nested account transactions into DataResponse.Transactions while keeping AccountID populated.
	for i := range data.Accounts {
		acctID := data.Accounts[i].ID
		for j := range data.Accounts[i].Transactions {
			tx := data.Accounts[i].Transactions[j]
			if tx.AccountID == "" {
				tx.AccountID = acctID
			}
			data.Transactions = append(data.Transactions, tx)
		}
	}

	return &data, nil
}

// Probe performs a read-only diagnostic request against the SimpleFIN /accounts endpoint.
// Non-2xx HTTP responses are returned in ProbeResponse (with nil error) so diagnostics
// can surface the exact status code, Retry-After header, and sanitized response body.
func (c *httpClient) Probe(ctx context.Context, accessURL string, opts ProbeOptions) (*ProbeResponse, error) {
	parsed, err := url.Parse(strings.TrimSpace(accessURL))
	if err != nil || parsed.User == nil {
		return nil, ErrInvalidAccessURL
	}

	username := parsed.User.Username()
	password, _ := parsed.User.Password()

	cleanURL := *parsed
	cleanURL.User = nil
	cleanURL.Path = strings.TrimRight(cleanURL.Path, "/") + "/accounts"

	q := cleanURL.Query()
	if opts.Mode == ProbeModeBalancesOnly {
		q.Set("balances-only", "1")
	} else {
		if !opts.StartDate.IsZero() {
			q.Set("start-date", strconv.FormatInt(opts.StartDate.Unix(), 10))
		}
		q.Set("pending", "1")
	}
	cleanURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanURL.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build probe request: %w", err)
	}
	req.SetBasicAuth(username, password)

	start := time.Now()
	resp, err := c.http.Do(req)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("simplefin probe failed: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeDecodeBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to read simplefin probe response: %w", err)
	}

	out := &ProbeResponse{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
		RequestURL: cleanURL.String(),
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		if raw := resp.Header.Get("Retry-After"); raw != "" {
			if secs, convErr := strconv.Atoi(strings.TrimSpace(raw)); convErr == nil && secs > 0 {
				out.RetryAfterSecs = secs
			}
		}
	}

	rawBody := string(bodyBytes)
	if len(rawBody) > maxProbeRawBodyBytes {
		rawBody = rawBody[:maxProbeRawBodyBytes]
		out.RawBodyTruncated = true
	}
	out.RawBody = sanitizeProbeBody(rawBody, username, password)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var data DataResponse
		if decErr := json.Unmarshal(bodyBytes, &data); decErr != nil {
			out.DecodeError = decErr.Error()
		} else {
			for i := range data.Accounts {
				acctID := data.Accounts[i].ID
				for j := range data.Accounts[i].Transactions {
					tx := data.Accounts[i].Transactions[j]
					if tx.AccountID == "" {
						tx.AccountID = acctID
					}
					data.Transactions = append(data.Transactions, tx)
				}
			}
			out.Data = &data
		}
	}

	return out, nil
}

func sanitizeProbeBody(body, username, password string) string {
	out := body
	if len(password) >= 4 {
		out = strings.ReplaceAll(out, password, "[REDACTED]")
	}
	if len(username) >= 4 {
		out = strings.ReplaceAll(out, username, "[REDACTED]")
	}
	return out
}

func parseRateLimitError(resp *http.Response) error {
	retryAfter := 60 * time.Second
	if raw := resp.Header.Get("Retry-After"); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			retryAfter = time.Duration(secs) * time.Second
		}
	}
	return &RateLimitError{RetryAfter: retryAfter}
}
