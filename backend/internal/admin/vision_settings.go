package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/jackc/pgx/v5"
)

// ReceiptVisionSettingsDTO is the admin-facing view of receipt_vision_settings.
// It never carries the API key: only whether one is configured.
type ReceiptVisionSettingsDTO struct {
	Enabled        bool       `json:"enabled"`
	BaseURL        string     `json:"base_url"`
	Model          string     `json:"model"`
	HasAPIKey      bool       `json:"has_api_key"`
	TimeoutSeconds int        `json:"timeout_seconds"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

const (
	minVisionTimeoutSeconds = 5
	maxVisionTimeoutSeconds = 180
	defaultVisionTimeout    = 60
	visionProbeTimeout      = 10 * time.Second
)

// GetReceiptVisionSettings returns the global vision configuration for the
// Receipt Vision admin tab.
func (h *Handler) GetReceiptVisionSettings(w http.ResponseWriter, r *http.Request) {
	var dto ReceiptVisionSettingsDTO
	err := db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		return scanReceiptVisionSettings(r, tx, &dto)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Migration seeds the singleton row; a missing row simply means
			// "never configured".
			writeJSON(w, http.StatusOK, ReceiptVisionSettingsDTO{TimeoutSeconds: defaultVisionTimeout})
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_load_receipt_vision_settings")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func scanReceiptVisionSettings(r *http.Request, tx pgx.Tx, dto *ReceiptVisionSettingsDTO) error {
	var updatedAt time.Time
	var hasKey bool
	err := tx.QueryRow(r.Context(), `
		SELECT enabled, base_url, model,
		       (encrypted_api_key IS NOT NULL AND BTRIM(encrypted_api_key) <> '') AS has_api_key,
		       timeout_seconds, updated_at
		FROM receipt_vision_settings
		WHERE id = 1
	`).Scan(&dto.Enabled, &dto.BaseURL, &dto.Model, &hasKey, &dto.TimeoutSeconds, &updatedAt)
	if err != nil {
		return err
	}
	dto.HasAPIKey = hasKey
	dto.UpdatedAt = &updatedAt
	return nil
}

// UpdateReceiptVisionSettings validates and persists the global vision
// configuration. The API key is sealed with the vault and never echoed back;
// omitting api_key preserves the stored one, and clear_api_key removes it.
func (h *Handler) UpdateReceiptVisionSettings(w http.ResponseWriter, r *http.Request) {
	callerID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req struct {
		Enabled        *bool   `json:"enabled"`
		BaseURL        *string `json:"base_url"`
		Model          *string `json:"model"`
		APIKey         *string `json:"api_key"`
		ClearAPIKey    bool    `json:"clear_api_key"`
		TimeoutSeconds *int    `json:"timeout_seconds"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	// Merge against the stored row so a partial PATCH-style body keeps the
	// existing values for anything it does not mention.
	var current ReceiptVisionSettingsDTO
	var currentEncrypted *string
	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		if sErr := scanReceiptVisionSettings(r, tx, &current); sErr != nil {
			return sErr
		}
		return tx.QueryRow(r.Context(), `
			SELECT encrypted_api_key FROM receipt_vision_settings WHERE id = 1
		`).Scan(&currentEncrypted)
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_receipt_vision_settings")
		return
	}

	enabled := current.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	baseURL := current.BaseURL
	if req.BaseURL != nil {
		baseURL = strings.TrimSpace(*req.BaseURL)
	}
	model := current.Model
	if req.Model != nil {
		model = strings.TrimSpace(*req.Model)
	}
	timeout := current.TimeoutSeconds
	if timeout == 0 {
		timeout = defaultVisionTimeout
	}
	if req.TimeoutSeconds != nil {
		timeout = *req.TimeoutSeconds
	}

	if baseURL != "" && !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		writeErr(w, http.StatusBadRequest, "base_url_must_be_http_or_https")
		return
	}
	if enabled && (baseURL == "" || model == "") {
		writeErr(w, http.StatusBadRequest, "base_url_and_model_required_when_enabled")
		return
	}
	if timeout < minVisionTimeoutSeconds || timeout > maxVisionTimeoutSeconds {
		writeErr(w, http.StatusBadRequest, "timeout_seconds_must_be_between_5_and_180")
		return
	}

	// Resolve the final encrypted key: clear wins, a supplied key is sealed,
	// an omitted/blank key preserves what is stored.
	encryptedAPIKey := currentEncrypted
	if req.ClearAPIKey {
		encryptedAPIKey = nil
	} else if req.APIKey != nil && strings.TrimSpace(*req.APIKey) != "" {
		if h.vault == nil {
			writeErr(w, http.StatusInternalServerError, "vault_unavailable")
			return
		}
		sealed, sErr := h.vault.Encrypt(strings.TrimSpace(*req.APIKey))
		if sErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed_to_encrypt_api_key")
			return
		}
		encryptedAPIKey = &sealed
	}

	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		_, uErr := tx.Exec(r.Context(), `
			INSERT INTO receipt_vision_settings (
				id, enabled, base_url, model, encrypted_api_key, timeout_seconds,
				updated_by_admin_id, updated_at
			)
			VALUES (1, $1, $2, $3, $4, $5, $6, NOW())
			ON CONFLICT (id) DO UPDATE
			SET enabled = EXCLUDED.enabled,
			    base_url = EXCLUDED.base_url,
			    model = EXCLUDED.model,
			    encrypted_api_key = EXCLUDED.encrypted_api_key,
			    timeout_seconds = EXCLUDED.timeout_seconds,
			    updated_by_admin_id = EXCLUDED.updated_by_admin_id,
			    updated_at = NOW()
		`, enabled, baseURL, model, encryptedAPIKey, timeout, callerID)
		return uErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_update_receipt_vision_settings")
		return
	}

	writeJSON(w, http.StatusOK, ReceiptVisionSettingsDTO{
		Enabled:        enabled,
		BaseURL:        baseURL,
		Model:          model,
		HasAPIKey:      encryptedAPIKey != nil && strings.TrimSpace(*encryptedAPIKey) != "",
		TimeoutSeconds: timeout,
		UpdatedAt:      timePtrNow(),
	})
}

func timePtrNow() *time.Time {
	now := time.Now().UTC()
	return &now
}

// TestReceiptVision probes the configured (or request-supplied) endpoint with a
// short-timeout GET /models so admins can validate a base URL and API key
// before enabling extraction. It never returns the key.
func (h *Handler) TestReceiptVision(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL *string `json:"base_url"`
		Model   *string `json:"model"`
		APIKey  *string `json:"api_key"`
	}
	// The body is optional: an empty probe reuses the stored configuration.
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	}

	baseURL := strings.TrimSpace(derefStringPtr(req.BaseURL))
	model := strings.TrimSpace(derefStringPtr(req.Model))
	apiKey := strings.TrimSpace(derefStringPtr(req.APIKey))

	if baseURL == "" || model == "" || (apiKey == "" && req.APIKey == nil) {
		// Fill blanks from the stored row (decrypting the key in memory only).
		// The stored API key belongs to the stored host: it is only reused when
		// the request does not redirect the probe at a different base URL, so a
		// credential can never be forwarded to an arbitrary host.
		requestBase := parser.NormalizeVisionBaseURL(baseURL)
		err := db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
			var dto ReceiptVisionSettingsDTO
			if sErr := scanReceiptVisionSettings(r, tx, &dto); sErr != nil {
				return sErr
			}
			var encrypted *string
			if sErr := tx.QueryRow(r.Context(), `
				SELECT encrypted_api_key FROM receipt_vision_settings WHERE id = 1
			`).Scan(&encrypted); sErr != nil {
				return sErr
			}
			storedBase := parser.NormalizeVisionBaseURL(dto.BaseURL)
			if baseURL == "" {
				baseURL = strings.TrimSpace(dto.BaseURL)
			}
			if model == "" {
				model = strings.TrimSpace(dto.Model)
			}
			baseUnchanged := requestBase == "" || requestBase == storedBase
			if apiKey == "" && req.APIKey == nil && baseUnchanged && encrypted != nil && h.vault != nil {
				if plain, dErr := h.vault.Decrypt(*encrypted); dErr == nil {
					apiKey = strings.TrimSpace(plain)
				}
			}
			return nil
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed_to_load_receipt_vision_settings")
			return
		}
	}

	result := ReceiptVisionTestResult{OK: false}
	if baseURL == "" {
		result.Error = "no base url configured"
		writeJSON(w, http.StatusOK, result)
		return
	}
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		result.Error = "base url must start with http:// or https://"
		writeJSON(w, http.StatusOK, result)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), visionProbeTimeout)
	defer cancel()

	client := &http.Client{}
	candidates := parser.ModelsCandidates(baseURL)
	var lastStatus int
	for i, endpoint := range candidates {
		httpReq, rErr := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if rErr != nil {
			result.Error = "invalid endpoint url"
			writeJSON(w, http.StatusOK, result)
			return
		}
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, doErr := client.Do(httpReq)
		if doErr != nil {
			if ctx.Err() != nil {
				result.Error = "connection timed out"
			} else {
				result.Error = "connection failed"
			}
			writeJSON(w, http.StatusOK, result)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		lastStatus = resp.StatusCode

		if resp.StatusCode == http.StatusNotFound && i < len(candidates)-1 {
			continue // try the alternate models path
		}
		if resp.StatusCode >= 400 {
			result.StatusCode = &resp.StatusCode
			result.Error = "endpoint returned " + http.StatusText(resp.StatusCode)
			writeJSON(w, http.StatusOK, result)
			return
		}

		models, validJSON := parseVisionModels(body)
		if !validJSON {
			result.StatusCode = &resp.StatusCode
			result.Error = "endpoint did not return an OpenAI-compatible JSON model list"
			writeJSON(w, http.StatusOK, result)
			return
		}

		result.OK = true
		result.StatusCode = &resp.StatusCode
		result.Models = models
		if model != "" {
			for _, m := range models {
				if strings.EqualFold(m, model) {
					result.ModelFound = true
					break
				}
			}
		}
		writeJSON(w, http.StatusOK, result)
		return
	}
	if lastStatus > 0 {
		result.StatusCode = &lastStatus
	}
	if result.Error == "" {
		result.Error = "endpoint returned " + http.StatusText(lastStatus)
	}
	writeJSON(w, http.StatusOK, result)
}

// ReceiptVisionTestResult is the connectivity-probe response. It carries no
// credentials under any circumstance.
type ReceiptVisionTestResult struct {
	OK         bool     `json:"ok"`
	StatusCode *int     `json:"status_code,omitempty"`
	ModelFound bool     `json:"model_found"`
	Models     []string `json:"models,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// parseVisionModels parses an OpenAI-compatible {"data":[{"id":...}]} listing
// and returns sorted, deduplicated model IDs alongside whether the payload
// matched the expected JSON shape.
func parseVisionModels(body []byte) ([]string, bool) {
	var listing struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if jErr := json.Unmarshal(body, &listing); jErr != nil || listing.Data == nil {
		return nil, false
	}
	seen := make(map[string]struct{}, len(listing.Data))
	models := make([]string, 0, len(listing.Data))
	for _, m := range listing.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	sort.Strings(models)
	return models, true
}

func derefStringPtr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
