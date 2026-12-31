package privacy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WorkflowStarter is implemented by schedules.PrivacyStarter to avoid import cycles.
type WorkflowStarter interface {
	StartSync(ctx context.Context, scope temporalinternal.SyncScope) (string, error)
	StartWebhook(ctx context.Context, scope temporalinternal.SyncScope, eventID uuid.UUID) (string, error)
	StartGuardrailSync(ctx context.Context, scope temporalinternal.SyncScope, categoryIDs []uuid.UUID) (string, error)
	// EnsureMonthlyGuardrailSchedule registers the per-workspace 1st-of-month UTC cron
	// schedule (privacy-guardrail-monthly-<workspaceID>) that re-evaluates card
	// guardrails at month rollover so app-paused cards resume when the new month is funded.
	EnsureMonthlyGuardrailSchedule(ctx context.Context, scope temporalinternal.SyncScope) error
	// DeleteMonthlyGuardrailSchedule removes that schedule when Privacy is disconnected
	// or disabled.
	DeleteMonthlyGuardrailSchedule(ctx context.Context, workspaceID uuid.UUID) error
}

type Handler struct {
	pool         *pgxpool.Pool
	vault        crypto.Vault
	client       *Client
	workflows    WorkflowStarter
	appPublicURL string
}

func NewHandler(pool *pgxpool.Pool, vault crypto.Vault, client *Client, wf WorkflowStarter, appPublicURL string) *Handler {
	if client == nil {
		client = NewClient("", nil)
	}
	return &Handler{
		pool:         pool,
		vault:        vault,
		client:       client,
		workflows:    wf,
		appPublicURL: strings.TrimRight(strings.TrimSpace(appPublicURL), "/"),
	}
}

// EnqueueGuardrailsForCategories asynchronously triggers PrivacyGuardrailSyncWorkflow
// only when the workspace has an active Privacy connection with guardrail-enabled cards
// bound to at least one of the supplied category IDs. Safe to call with nil receiver.
func (h *Handler) EnqueueGuardrailsForCategories(ctx context.Context, wsID, userID uuid.UUID, categoryIDs []uuid.UUID) {
	if h == nil || h.pool == nil || h.workflows == nil || wsID == uuid.Nil || len(categoryIDs) == 0 {
		return
	}
	uniq := make([]uuid.UUID, 0, len(categoryIDs))
	seen := make(map[uuid.UUID]struct{}, len(categoryIDs))
	for _, id := range categoryIDs {
		if id == uuid.Nil {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return
	}

	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	go func() {
		defer cancel()
		rlsCtx := db.WithWorkspaceID(bgCtx, wsID)
		var matched []uuid.UUID
		err := db.WithWorkspaceTx(rlsCtx, h.pool, userID, func(tx pgx.Tx) error {
			var enabled bool
			err := tx.QueryRow(rlsCtx, `
				SELECT is_enabled FROM privacy_connections WHERE workspace_id = $1
			`, wsID).Scan(&enabled)
			if errors.Is(err, pgx.ErrNoRows) || !enabled {
				return nil
			}
			if err != nil {
				return err
			}
			rows, err := tx.Query(rlsCtx, `
				SELECT DISTINCT category_id
				FROM privacy_cards
				WHERE workspace_id = $1
				  AND category_id = ANY($2)
				  AND state <> 'CLOSED'
				  AND card_type <> 'SINGLE_USE'
				  AND (sync_envelope_limit = TRUE OR auto_pause_when_depleted = TRUE)
			`, wsID, uniq)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var cid uuid.UUID
				if err := rows.Scan(&cid); err != nil {
					return err
				}
				matched = append(matched, cid)
			}
			return rows.Err()
		})
		if err != nil || len(matched) == 0 {
			return
		}
		if _, err := h.workflows.StartGuardrailSync(bgCtx, temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}, matched); err != nil {
			slog.Warn("failed to enqueue privacy guardrail sync", "workspace_id", wsID, "error", err)
		}
	}()
}

// EnqueueGuardrailsForWorkspace asynchronously triggers PrivacyGuardrailSyncWorkflow for
// all categories in the workspace that have at least one active guardrail-enabled Privacy card.
func (h *Handler) EnqueueGuardrailsForWorkspace(ctx context.Context, wsID, userID uuid.UUID) {
	if h == nil || h.pool == nil || h.workflows == nil || wsID == uuid.Nil {
		return
	}
	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	go func() {
		defer cancel()
		rlsCtx := db.WithWorkspaceID(bgCtx, wsID)
		var matched []uuid.UUID
		err := db.WithWorkspaceTx(rlsCtx, h.pool, userID, func(tx pgx.Tx) error {
			var qErr error
			matched, qErr = ListGuardrailCategoryIDs(rlsCtx, tx, wsID)
			return qErr
		})
		if err != nil || len(matched) == 0 {
			return
		}
		if _, err := h.workflows.StartGuardrailSync(bgCtx, temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}, matched); err != nil {
			slog.Warn("failed to enqueue workspace privacy guardrail sync", "workspace_id", wsID, "error", err)
		}
	}()
}

// PrivacyEnabled reports whether the workspace has an enabled Privacy.com connection.
// The API uses it to lazily backfill the monthly guardrail schedule for workspaces that
// connected Privacy before the schedule existed, without creating schedules for
// workspaces that never use Privacy.
func (h *Handler) PrivacyEnabled(ctx context.Context, wsID, userID uuid.UUID) (bool, error) {
	if h == nil || h.pool == nil || wsID == uuid.Nil {
		return false, nil
	}
	rlsCtx := db.WithWorkspaceID(ctx, wsID)
	var enabled bool
	err := db.WithWorkspaceTx(rlsCtx, h.pool, userID, func(tx pgx.Tx) error {
		var qErr error
		qErr = tx.QueryRow(rlsCtx, `
			SELECT is_enabled FROM privacy_connections WHERE workspace_id = $1
		`, wsID).Scan(&enabled)
		if errors.Is(qErr, pgx.ErrNoRows) {
			enabled = false
			return nil
		}
		return qErr
	})
	return enabled, err
}

// GuardrailSyncMiddleware fires an asynchronous guardrail sync after successful 2xx
// mutations on budget and transaction endpoints that can change category Remaining balances.
func (h *Handler) GuardrailSyncMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h == nil || h.workflows == nil || r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		shouldSync := strings.HasPrefix(p, "/api/v1/budget/categories/") ||
			strings.HasPrefix(p, "/api/v1/budget/reallocate") ||
			strings.HasPrefix(p, "/api/v1/budget/reallocations/") ||
			// copy-month initializes (or re-initializes) the current month's
			// monthly_category_budgets baselines, which changes every category's
			// Remaining balance and can fund a previously depleted card. close-month
			// is deliberately absent: it answers 202 before the new month's rows exist,
			// so MonthEndRolloverWorkflow runs the guardrail sync after it commits them.
			strings.HasPrefix(p, "/api/v1/budget/copy-month") ||
			strings.HasPrefix(p, "/api/v1/transactions")
		if !shouldSync {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.status >= 200 && rec.status < 300 {
			if wsID, userID, ok := requireScope(r); ok {
				h.EnqueueGuardrailsForWorkspace(r.Context(), wsID, userID)
			}
		}
	})
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (h *Handler) webhookURL(workspaceID uuid.UUID) string {
	base := h.appPublicURL
	if base == "" {
		base = "http://localhost:5173"
	}
	return fmt.Sprintf("%s/api/v1/privacy/webhook/%s", base, workspaceID.String())
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func requireScope(r *http.Request) (uuid.UUID, uuid.UUID, bool) {
	wsCtx, err := middleware.GetWorkspaceContext(r.Context())
	if err != nil || wsCtx.WorkspaceID == uuid.Nil {
		return uuid.Nil, uuid.Nil, false
	}
	userID, err := middleware.GetUserID(r.Context())
	if err != nil || userID == uuid.Nil {
		return uuid.Nil, uuid.Nil, false
	}
	return wsCtx.WorkspaceID, userID, true
}

type statusResponse struct {
	Connected             bool       `json:"connected"`
	IsEnabled             bool       `json:"is_enabled"`
	ShowDeclinedInCatchup bool       `json:"show_declined_in_catchup"`
	HasWebhookSecret      bool       `json:"has_webhook_secret"`
	WebhookURL            string     `json:"webhook_url"`
	ClearingAccountID     *uuid.UUID `json:"clearing_account_id,omitempty"`
	LastSyncedAt          *time.Time `json:"last_synced_at,omitempty"`
	LastSyncStatus        string     `json:"last_sync_status,omitempty"`
	LastSyncError         *string    `json:"last_sync_error,omitempty"`
}

func (h *Handler) GetStatus(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	resp := statusResponse{
		Connected:  false,
		WebhookURL: h.webhookURL(wsID),
	}
	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		var hasSecret bool
		err := tx.QueryRow(ctx, `
			SELECT is_enabled, show_declined_in_catchup,
			       (encrypted_webhook_secret IS NOT NULL AND octet_length(encrypted_webhook_secret) > 0),
			       clearing_account_id, last_synced_at, last_sync_status, last_sync_error
			FROM privacy_connections
			WHERE workspace_id = $1
		`, wsID).Scan(
			&resp.IsEnabled, &resp.ShowDeclinedInCatchup, &hasSecret,
			&resp.ClearingAccountID, &resp.LastSyncedAt, &resp.LastSyncStatus, &resp.LastSyncError,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		resp.Connected = true
		resp.HasWebhookSecret = hasSecret
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load Privacy.com status")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

type connectRequest struct {
	APIKey                string `json:"api_key"`
	WebhookSecret         string `json:"webhook_secret"`
	ShowDeclinedInCatchup *bool  `json:"show_declined_in_catchup"`
}

func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req connectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		writeErr(w, http.StatusBadRequest, "api_key is required")
		return
	}

	if err := h.client.ValidateAPIKey(r.Context(), apiKey); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
			writeErr(w, http.StatusBadRequest, "Privacy.com rejected the API key")
			return
		}
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("could not verify Privacy.com API key: %v", err))
		return
	}

	encKeyStr, err := h.vault.Encrypt(apiKey)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt API key")
		return
	}
	encKey := []byte(encKeyStr)
	var encSecret []byte
	if wh := strings.TrimSpace(req.WebhookSecret); wh != "" {
		encSecretStr, err := h.vault.Encrypt(wh)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to encrypt webhook secret")
			return
		}
		encSecret = []byte(encSecretStr)
	}
	showDeclined := true
	if req.ShowDeclinedInCatchup != nil {
		showDeclined = *req.ShowDeclinedInCatchup
	}

	var clearingID uuid.UUID
	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err = db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO privacy_connections (
				workspace_id, encrypted_api_key, encrypted_webhook_secret,
				connected_by_user_id, is_enabled, show_declined_in_catchup, last_sync_status
			)
			VALUES ($1, $2, $3, $4, TRUE, $5, 'PENDING')
			ON CONFLICT (workspace_id) DO UPDATE SET
				encrypted_api_key        = EXCLUDED.encrypted_api_key,
				encrypted_webhook_secret = COALESCE(EXCLUDED.encrypted_webhook_secret, privacy_connections.encrypted_webhook_secret),
				connected_by_user_id     = EXCLUDED.connected_by_user_id,
				is_enabled               = TRUE,
				show_declined_in_catchup = EXCLUDED.show_declined_in_catchup,
				last_sync_error          = NULL,
				updated_at               = NOW()
		`, wsID, encKey, encSecret, userID, showDeclined); err != nil {
			return err
		}
		var cErr error
		clearingID, cErr = EnsureClearingAccount(ctx, tx, wsID)
		return cErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to save Privacy.com connection")
		return
	}

	var workflowID string
	if h.workflows != nil {
		if wfID, err := h.workflows.StartSync(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}); err != nil {
			slog.Warn("failed to start initial privacy sync", "workspace_id", wsID, "error", err)
		} else {
			workflowID = wfID
		}
		// The monthly guardrail schedule is convenience for month-boundary auto-resume;
		// a failure here must not fail the connect.
		if err := h.workflows.EnsureMonthlyGuardrailSchedule(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}); err != nil {
			slog.Warn("failed to ensure monthly privacy guardrail schedule", "workspace_id", wsID, "error", err)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"connected":                true,
		"is_enabled":               true,
		"show_declined_in_catchup": showDeclined,
		"has_webhook_secret":       len(encSecret) > 0,
		"webhook_url":              h.webhookURL(wsID),
		"clearing_account_id":      clearingID,
		"workflow_id":              workflowID,
	})
}

type updateSettingsRequest struct {
	IsEnabled             *bool   `json:"is_enabled"`
	ShowDeclinedInCatchup *bool   `json:"show_declined_in_catchup"`
	APIKey                *string `json:"api_key"`
	WebhookSecret         *string `json:"webhook_secret"`
}

func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req updateSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var encKey *[]byte
	if req.APIKey != nil && strings.TrimSpace(*req.APIKey) != "" {
		k := strings.TrimSpace(*req.APIKey)
		if err := h.client.ValidateAPIKey(r.Context(), k); err != nil {
			writeErr(w, http.StatusBadRequest, "Privacy.com rejected the new API key")
			return
		}
		encStr, err := h.vault.Encrypt(k)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to encrypt API key")
			return
		}
		enc := []byte(encStr)
		encKey = &enc
	}
	var clearSecret bool
	var encSecret *[]byte
	if req.WebhookSecret != nil {
		s := strings.TrimSpace(*req.WebhookSecret)
		if s == "" {
			clearSecret = true
		} else {
			encStr, err := h.vault.Encrypt(s)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "failed to encrypt webhook secret")
				return
			}
			enc := []byte(encStr)
			encSecret = &enc
		}
	}

	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		if req.IsEnabled != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_connections SET is_enabled = $2, updated_at = NOW() WHERE workspace_id = $1
			`, wsID, *req.IsEnabled); err != nil {
				return err
			}
		}
		if req.ShowDeclinedInCatchup != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_connections SET show_declined_in_catchup = $2, updated_at = NOW() WHERE workspace_id = $1
			`, wsID, *req.ShowDeclinedInCatchup); err != nil {
				return err
			}
		}
		if encKey != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_connections SET encrypted_api_key = $2, updated_at = NOW() WHERE workspace_id = $1
			`, wsID, *encKey); err != nil {
				return err
			}
		}
		if clearSecret {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_connections SET encrypted_webhook_secret = NULL, updated_at = NOW() WHERE workspace_id = $1
			`, wsID); err != nil {
				return err
			}
		} else if encSecret != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_connections SET encrypted_webhook_secret = $2, updated_at = NOW() WHERE workspace_id = $1
			`, wsID, *encSecret); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to update Privacy.com settings")
		return
	}
	if req.IsEnabled != nil && h.workflows != nil {
		scope := temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}
		var schedErr error
		if *req.IsEnabled {
			schedErr = h.workflows.EnsureMonthlyGuardrailSchedule(r.Context(), scope)
		} else {
			schedErr = h.workflows.DeleteMonthlyGuardrailSchedule(r.Context(), wsID)
		}
		if schedErr != nil {
			slog.Warn("failed to reconcile monthly privacy guardrail schedule",
				"workspace_id", wsID, "is_enabled", *req.IsEnabled, "error", schedErr)
		}
	}
	h.GetStatus(w, r)
}

func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM privacy_connections WHERE workspace_id = $1`, wsID)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to disconnect Privacy.com")
		return
	}
	if h.workflows != nil {
		if err := h.workflows.DeleteMonthlyGuardrailSchedule(r.Context(), wsID); err != nil {
			slog.Warn("failed to delete monthly privacy guardrail schedule", "workspace_id", wsID, "error", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) TriggerSync(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.workflows == nil {
		writeErr(w, http.StatusServiceUnavailable, "workflow service unavailable")
		return
	}
	wfID, err := h.workflows.StartSync(r.Context(), temporalinternal.SyncScope{
		WorkspaceID: wsID,
		UserID:      userID,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to start Privacy.com sync")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"workflow_id": wfID})
}

func (h *Handler) ListCards(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	includeClosed := strings.EqualFold(r.URL.Query().Get("includeClosed"), "true")
	cards := []Card{}

	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT pc.id, pc.workspace_id, pc.card_token, pc.last_four, pc.memo, pc.hostname,
			       pc.card_type, pc.state, pc.spend_limit_cents, pc.spend_limit_duration,
			       pc.category_id, c.name, pc.sync_envelope_limit, pc.auto_pause_when_depleted,
			       pc.paused_by_app,
			       (pc.card_type = 'SINGLE_USE' AND EXISTS(
			           SELECT 1 FROM privacy_transactions pt
			           WHERE pt.card_token = pc.card_token AND pt.result = 'APPROVED'
			       )) AS is_spent_single_use,
			       pc.created_at, pc.updated_at
			FROM privacy_cards pc
			LEFT JOIN categories c ON c.id = pc.category_id AND c.workspace_id = pc.workspace_id
			WHERE pc.workspace_id = $1
			ORDER BY pc.created_at DESC
		`, wsID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var card Card
			if err := rows.Scan(
				&card.ID, &card.WorkspaceID, &card.CardToken, &card.LastFour, &card.Memo, &card.Hostname,
				&card.CardType, &card.State, &card.SpendLimitCents, &card.SpendLimitDuration,
				&card.CategoryID, &card.CategoryName, &card.SyncEnvelopeLimit, &card.AutoPauseWhenDepleted,
				&card.PausedByApp, &card.IsSpentSingleUse, &card.CreatedAt, &card.UpdatedAt,
			); err != nil {
				return err
			}
			if !includeClosed && (card.State == CardStateClosed || card.IsSpentSingleUse) {
				continue
			}
			cards = append(cards, card)
		}
		return rows.Err()
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to list Privacy.com cards")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards})
}

type createCardRequest struct {
	Type                  string     `json:"type"`
	Memo                  string     `json:"memo"`
	SpendLimitCents       int64      `json:"spend_limit_cents"`
	SpendLimitDuration    string     `json:"spend_limit_duration"`
	CategoryID            *uuid.UUID `json:"category_id"`
	SyncEnvelopeLimit     bool       `json:"sync_envelope_limit"`
	AutoPauseWhenDepleted bool       `json:"auto_pause_when_depleted"`
}

var errCategoryNotInWorkspace = errors.New("category not found in workspace")

func validateCategoryBelongsToWorkspace(ctx context.Context, tx pgx.Tx, wsID, categoryID uuid.UUID) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM categories WHERE id = $1 AND workspace_id = $2)
	`, categoryID, wsID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return errCategoryNotInWorkspace
	}
	return nil
}

func (h *Handler) CreateCard(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req createCardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	cardType := strings.ToUpper(strings.TrimSpace(req.Type))
	if cardType == "" {
		cardType = CardTypeMerchantLocked
	}
	duration := strings.ToUpper(strings.TrimSpace(req.SpendLimitDuration))
	if duration == "" {
		if cardType == CardTypeSingleUse {
			duration = DurationTransaction
		} else {
			duration = DurationMonthly
		}
	}
	memo := strings.TrimSpace(req.Memo)
	if memo == "" {
		writeErr(w, http.StatusBadRequest, "memo is required")
		return
	}

	var catID *uuid.UUID
	if req.CategoryID != nil && *req.CategoryID != uuid.Nil {
		id := *req.CategoryID
		catID = &id
	}

	var apiKey string
	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		var encKey []byte
		if err := tx.QueryRow(ctx, `
			SELECT encrypted_api_key FROM privacy_connections WHERE workspace_id = $1 AND is_enabled = TRUE
		`, wsID).Scan(&encKey); err != nil {
			return err
		}
		if catID != nil {
			if err := validateCategoryBelongsToWorkspace(ctx, tx, wsID, *catID); err != nil {
				return err
			}
		}
		plain, err := h.vault.Decrypt(string(encKey))
		if err != nil {
			return err
		}
		apiKey = plain
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusBadRequest, "Privacy.com is not connected")
		return
	}
	if errors.Is(err, errCategoryNotInWorkspace) {
		writeErr(w, http.StatusBadRequest, "category not found in workspace")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load Privacy.com credentials")
		return
	}

	remote, err := h.client.CreateCard(r.Context(), apiKey, CreateRemoteCardRequest{
		Type:               cardType,
		Memo:               memo,
		SpendLimit:         CeilWholeDollarCents(req.SpendLimitCents),
		SpendLimitDuration: duration,
	})
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			writeErr(w, http.StatusBadGateway, apiErr.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("failed to create Privacy.com card: %v", err))
		return
	}

	var saved Card
	err = db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		if err := UpsertCard(ctx, tx, wsID, *remote); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			UPDATE privacy_cards
			SET category_id = $3,
			    sync_envelope_limit = $4,
			    auto_pause_when_depleted = $5,
			    updated_at = NOW()
			WHERE card_token = $1 AND workspace_id = $2
			RETURNING id, workspace_id, card_token, last_four, memo, hostname,
			          card_type, state, spend_limit_cents, spend_limit_duration,
			          category_id, sync_envelope_limit, auto_pause_when_depleted,
			          paused_by_app, created_at, updated_at
		`, remote.Token, wsID, catID, req.SyncEnvelopeLimit, req.AutoPauseWhenDepleted).Scan(
			&saved.ID, &saved.WorkspaceID, &saved.CardToken, &saved.LastFour, &saved.Memo, &saved.Hostname,
			&saved.CardType, &saved.State, &saved.SpendLimitCents, &saved.SpendLimitDuration,
			&saved.CategoryID, &saved.SyncEnvelopeLimit, &saved.AutoPauseWhenDepleted,
			&saved.PausedByApp, &saved.CreatedAt, &saved.UpdatedAt,
		)
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "card created at Privacy.com but failed to save locally")
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

type updateCardRequest struct {
	CategoryID            *uuid.UUID `json:"category_id"`
	ClearCategory         bool       `json:"clear_category"`
	SyncEnvelopeLimit     *bool      `json:"sync_envelope_limit"`
	AutoPauseWhenDepleted *bool      `json:"auto_pause_when_depleted"`
	State                 *string    `json:"state"`
	Memo                  *string    `json:"memo"`
	SpendLimitCents       *int64     `json:"spend_limit_cents"`
}

func (h *Handler) UpdateCard(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	cardToken := strings.TrimSpace(chi.URLParam(r, "cardToken"))
	if cardToken == "" {
		writeErr(w, http.StatusBadRequest, "cardToken is required")
		return
	}
	var req updateCardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	wantsRemote := req.State != nil || req.Memo != nil || req.SpendLimitCents != nil
	if wantsRemote {
		wsCtx, _ := middleware.GetWorkspaceContext(r.Context())
		if wsCtx.Role != middleware.RoleOwner {
			writeErr(w, http.StatusForbidden, "only workspace Owners can modify Privacy.com card state, limit, or memo")
			return
		}
	}

	var catID *uuid.UUID
	if !req.ClearCategory && req.CategoryID != nil && *req.CategoryID != uuid.Nil {
		id := *req.CategoryID
		catID = &id
	}

	ctx := db.WithWorkspaceID(r.Context(), wsID)
	var currentState, apiKey string
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT state FROM privacy_cards WHERE card_token = $1 AND workspace_id = $2
		`, cardToken, wsID).Scan(&currentState); err != nil {
			return err
		}
		if catID != nil {
			if err := validateCategoryBelongsToWorkspace(ctx, tx, wsID, *catID); err != nil {
				return err
			}
		}
		if wantsRemote {
			var encKey []byte
			if err := tx.QueryRow(ctx, `
				SELECT encrypted_api_key FROM privacy_connections WHERE workspace_id = $1 AND is_enabled = TRUE
			`, wsID).Scan(&encKey); err != nil {
				return err
			}
			plain, err := h.vault.Decrypt(string(encKey))
			if err != nil {
				return err
			}
			apiKey = plain
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "card not found")
		return
	}
	if errors.Is(err, errCategoryNotInWorkspace) {
		writeErr(w, http.StatusBadRequest, "category not found in workspace")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load card")
		return
	}

	var remote *RemoteCard
	if wantsRemote {
		patch := UpdateRemoteCardRequest{
			State:      req.State,
			Memo:       req.Memo,
			SpendLimit: req.SpendLimitCents,
		}
		var uErr error
		remote, uErr = h.client.UpdateCard(r.Context(), apiKey, cardToken, currentState, patch)
		if errors.Is(uErr, ErrClosedCardNotEditable) {
			writeErr(w, http.StatusConflict, uErr.Error())
			return
		}
		if uErr != nil {
			writeErr(w, http.StatusBadGateway, uErr.Error())
			return
		}
	}

	var saved Card
	err = db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		if remote != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_cards
				SET state = $3,
				    memo = $4,
				    spend_limit_cents = $5,
				    paused_by_app = CASE WHEN $6 THEN FALSE ELSE paused_by_app END,
				    updated_at = NOW()
				WHERE card_token = $1 AND workspace_id = $2
			`, cardToken, wsID, remote.State, remote.Memo, remote.SpendLimit, req.State != nil); err != nil {
				return err
			}
		}
		if req.ClearCategory {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_cards SET category_id = NULL, updated_at = NOW()
				WHERE card_token = $1 AND workspace_id = $2
			`, cardToken, wsID); err != nil {
				return err
			}
		} else if catID != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_cards SET category_id = $3, updated_at = NOW()
				WHERE card_token = $1 AND workspace_id = $2
			`, cardToken, wsID, *catID); err != nil {
				return err
			}
		}
		if req.SyncEnvelopeLimit != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_cards SET sync_envelope_limit = $3, updated_at = NOW()
				WHERE card_token = $1 AND workspace_id = $2
			`, cardToken, wsID, *req.SyncEnvelopeLimit); err != nil {
				return err
			}
		}
		if req.AutoPauseWhenDepleted != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_cards SET auto_pause_when_depleted = $3, updated_at = NOW()
				WHERE card_token = $1 AND workspace_id = $2
			`, cardToken, wsID, *req.AutoPauseWhenDepleted); err != nil {
				return err
			}
		}

		return tx.QueryRow(ctx, `
			SELECT pc.id, pc.workspace_id, pc.card_token, pc.last_four, pc.memo, pc.hostname,
			       pc.card_type, pc.state, pc.spend_limit_cents, pc.spend_limit_duration,
			       pc.category_id, c.name, pc.sync_envelope_limit, pc.auto_pause_when_depleted,
			       pc.paused_by_app, pc.created_at, pc.updated_at
			FROM privacy_cards pc
			LEFT JOIN categories c ON c.id = pc.category_id AND c.workspace_id = pc.workspace_id
			WHERE pc.card_token = $1 AND pc.workspace_id = $2
		`, cardToken, wsID).Scan(
			&saved.ID, &saved.WorkspaceID, &saved.CardToken, &saved.LastFour, &saved.Memo, &saved.Hostname,
			&saved.CardType, &saved.State, &saved.SpendLimitCents, &saved.SpendLimitDuration,
			&saved.CategoryID, &saved.CategoryName, &saved.SyncEnvelopeLimit, &saved.AutoPauseWhenDepleted,
			&saved.PausedByApp, &saved.CreatedAt, &saved.UpdatedAt,
		)
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to update card")
		return
	}

	if saved.CategoryID != nil && (saved.SyncEnvelopeLimit || saved.AutoPauseWhenDepleted) {
		h.EnqueueGuardrailsForCategories(r.Context(), wsID, userID, []uuid.UUID{*saved.CategoryID})
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *Handler) ListDeclined(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var notices []DeclinedNotice
	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err := db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		var lErr error
		notices, lErr = ListDeclinedNotices(ctx, tx, wsID, 25)
		return lErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to list declined Privacy.com authorizations")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"declined": notices})
}

func (h *Handler) DismissDeclined(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireScope(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid declined notice id")
		return
	}
	ctx := db.WithWorkspaceID(r.Context(), wsID)
	err = db.WithWorkspaceTx(ctx, h.pool, userID, func(tx pgx.Tx) error {
		_, uErr := tx.Exec(ctx, `
			UPDATE privacy_transactions
			SET dismissed_at = NOW(), updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, id, wsID)
		return uErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to dismiss declined notice")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleWebhook receives public Privacy.com webhooks, verifies HMAC-SHA256
// (failing closed with 401 when no webhook secret is configured or the signature
// is missing/invalid), inserts idempotently into privacy_webhook_events,
// and enqueues PrivacyWebhookWorkflow.
func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	wsID, err := uuid.Parse(chi.URLParam(r, "workspaceId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid workspaceId")
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to read webhook body")
		return
	}

	var connID uuid.UUID
	var resolvedWS, resolvedUser uuid.UUID
	var encSecret []byte
	var isEnabled bool
	err = h.pool.QueryRow(r.Context(), `
		SELECT id, workspace_id, user_id, encrypted_webhook_secret, is_enabled
		FROM privacy_lookup_connection_for_webhook($1)
	`, wsID).Scan(&connID, &resolvedWS, &resolvedUser, &encSecret, &isEnabled)
	if errors.Is(err, pgx.ErrNoRows) || !isEnabled {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "webhook lookup failed")
		return
	}

	if len(encSecret) == 0 {
		writeErr(w, http.StatusUnauthorized, "webhook secret is not configured")
		return
	}
	secretStr, err := h.vault.Decrypt(string(encSecret))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to decrypt webhook secret")
		return
	}
	sig := ExtractWebhookSignature(r.Header)
	if !VerifyWebhookSignature(rawBody, sig, secretStr) {
		writeErr(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}

	var meta struct {
		EventType string `json:"event_type"`
		Type      string `json:"type"`
		Token     string `json:"token"`
		Status    string `json:"status"`
		Result    string `json:"result"`
	}
	_ = json.Unmarshal(rawBody, &meta)
	eventType := strings.TrimSpace(meta.EventType)
	if eventType == "" {
		eventType = strings.TrimSpace(meta.Type)
	}
	if eventType == "" {
		eventType = "transaction"
	}
	sum := sha256.Sum256(rawBody)
	eventKey := fmt.Sprintf("%s:%s", wsID.String(), hex.EncodeToString(sum[:]))

	var eventID uuid.UUID
	inserted := false
	ctx := db.WithWorkspaceID(r.Context(), resolvedWS)
	err = db.WithWorkspaceTx(ctx, h.pool, resolvedUser, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO privacy_webhook_events (workspace_id, event_key, event_type, payload)
			VALUES ($1, $2, $3, $4::jsonb)
			ON CONFLICT (event_key) DO NOTHING
			RETURNING id
		`, resolvedWS, eventKey, eventType, string(rawBody)).Scan(&eventID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		inserted = true
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist webhook event")
		return
	}

	if inserted && h.workflows != nil {
		if _, err := h.workflows.StartWebhook(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: resolvedWS,
			UserID:      resolvedUser,
		}, eventID); err != nil {
			slog.Warn("failed to start privacy webhook workflow", "workspace_id", resolvedWS, "event_id", eventID, "error", err)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": !inserted})
}
