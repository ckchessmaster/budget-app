package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

// SyncWorkflow starts a durable PlaidSyncWorkflow for a workspace item without
// introducing an import cycle between internal/plaid and internal/temporal/workflows.
type SyncWorkflow interface {
	StartItemSync(ctx context.Context, scope temporalinternal.SyncScope, plaidItemID uuid.UUID) (string, error)
}

type Handler struct {
	pool     *pgxpool.Pool
	vault    crypto.Vault
	cfg      Config
	client   Client
	verifier *WebhookVerifier
	syncWF   SyncWorkflow
}

func NewHandler(pool *pgxpool.Pool, vault crypto.Vault, cfg Config, client Client, syncWF SyncWorkflow) *Handler {
	var verifier *WebhookVerifier
	if client != nil {
		verifier = NewWebhookVerifier(client)
	}
	return &Handler{
		pool:     pool,
		vault:    vault,
		cfg:      cfg,
		client:   client,
		verifier: verifier,
		syncWF:   syncWF,
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type PlaidAccountView struct {
	ID               uuid.UUID  `json:"id"`
	PlaidAccountID   string     `json:"plaid_account_id"`
	BudgetAccountID  *uuid.UUID `json:"budget_account_id"`
	Name             string     `json:"name"`
	Mask             *string    `json:"mask,omitempty"`
	AccountType      string     `json:"account_type"`
	AccountSubtype   string     `json:"account_subtype"`
	SuggestedType    string     `json:"suggested_type"`
	CurrentBalance   *string    `json:"current_balance,omitempty"`
	AvailableBalance *string    `json:"available_balance,omitempty"`
	IsoCurrencyCode  string     `json:"iso_currency_code"`
}

type PlaidItemView struct {
	ID              uuid.UUID          `json:"id"`
	PlaidItemID     string             `json:"plaid_item_id"`
	InstitutionID   string             `json:"institution_id"`
	InstitutionName string             `json:"institution_name"`
	Status          string             `json:"status"`
	LastSyncedAt    *time.Time         `json:"last_synced_at,omitempty"`
	LastSyncStatus  string             `json:"last_sync_status"`
	LastSyncError   *string            `json:"last_sync_error,omitempty"`
	CreatedAt       time.Time          `json:"created_at"`
	Accounts        []PlaidAccountView `json:"accounts"`
}

type PlaidStatusResponse struct {
	Configured                 bool            `json:"configured"`
	Env                        string          `json:"env"`
	IsDemo                     bool            `json:"is_demo"`
	PlaidEnabled               bool            `json:"plaid_enabled"`
	MaxAllowedItems            int             `json:"max_allowed_items"`
	ActiveItemsCount           int             `json:"active_items_count"`
	GlobalTrialMode            bool            `json:"global_trial_mode"`
	GlobalItemLimit            int             `json:"global_item_limit"`
	GlobalLifetimeItemsCreated int             `json:"global_lifetime_items_created"`
	Items                      []PlaidItemView `json:"items"`
}

func resolveWorkspaceAndDemo(ctx context.Context, tx pgx.Tx) (uuid.UUID, bool, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return uuid.Nil, false, err
	}
	var isDemo bool
	if err := tx.QueryRow(ctx, `SELECT is_demo FROM workspaces WHERE id = $1`, wsID).Scan(&isDemo); err != nil {
		return uuid.Nil, false, err
	}
	return wsID, isDemo, nil
}

func (h *Handler) GetStatus(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	resp := PlaidStatusResponse{
		Configured: h.cfg.Enabled && h.client != nil,
		Env:        h.cfg.Env,
		Items:      []PlaidItemView{},
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, isDemo, err := resolveWorkspaceAndDemo(r.Context(), tx)
		if err != nil {
			return err
		}
		resp.IsDemo = isDemo

		if err := tx.QueryRow(r.Context(), `
			SELECT is_trial_mode, global_item_limit FROM plaid_system_settings WHERE id = 1
		`).Scan(&resp.GlobalTrialMode, &resp.GlobalItemLimit); err != nil {
			return err
		}

		var globalActive int
		if err := tx.QueryRow(r.Context(), `
			SELECT active_items_count, lifetime_items_created FROM plaid_global_item_counts()
		`).Scan(&globalActive, &resp.GlobalLifetimeItemsCreated); err != nil {
			return err
		}

		err = tx.QueryRow(r.Context(), `
			SELECT plaid_enabled, max_allowed_items
			FROM workspace_plaid_quotas
			WHERE workspace_id = $1
		`, wsID).Scan(&resp.PlaidEnabled, &resp.MaxAllowedItems)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		if isDemo {
			resp.PlaidEnabled = false
			return nil
		}

		itemRows, err := tx.Query(r.Context(), `
			SELECT id, plaid_item_id, institution_id, institution_name, status,
			       last_synced_at, last_sync_status, last_sync_error, created_at
			FROM plaid_items
			WHERE workspace_id = $1 AND status <> 'removed' AND plaid_item_id NOT LIKE 'pending:%'
			ORDER BY created_at DESC
		`, wsID)
		if err != nil {
			return err
		}
		var itemOrder []uuid.UUID
		itemsByID := make(map[uuid.UUID]*PlaidItemView)
		for itemRows.Next() {
			var it PlaidItemView
			if err := itemRows.Scan(
				&it.ID, &it.PlaidItemID, &it.InstitutionID, &it.InstitutionName, &it.Status,
				&it.LastSyncedAt, &it.LastSyncStatus, &it.LastSyncError, &it.CreatedAt,
			); err != nil {
				itemRows.Close()
				return err
			}
			it.Accounts = []PlaidAccountView{}
			if it.Status == "active" || it.Status == "login_required" {
				resp.ActiveItemsCount++
			}
			itemOrder = append(itemOrder, it.ID)
			itemsByID[it.ID] = &it
		}
		itemRows.Close()
		if err := itemRows.Err(); err != nil {
			return err
		}

		acctRows, err := tx.Query(r.Context(), `
			SELECT pa.id, pa.plaid_item_id, pa.plaid_account_id, pa.budget_account_id,
			       pa.name, pa.mask, pa.account_type, pa.account_subtype,
			       pa.current_balance, pa.available_balance, pa.iso_currency_code
			FROM plaid_accounts pa
			JOIN plaid_items pi ON pi.id = pa.plaid_item_id
			WHERE pa.workspace_id = $1 AND pi.status <> 'removed'
			ORDER BY pa.name ASC
		`, wsID)
		if err != nil {
			return err
		}
		defer acctRows.Close()
		for acctRows.Next() {
			var pa PlaidAccountView
			var itemUUID uuid.UUID
			var curBal, availBal *decimal.Decimal
			if err := acctRows.Scan(
				&pa.ID, &itemUUID, &pa.PlaidAccountID, &pa.BudgetAccountID,
				&pa.Name, &pa.Mask, &pa.AccountType, &pa.AccountSubtype,
				&curBal, &availBal, &pa.IsoCurrencyCode,
			); err != nil {
				return err
			}
			pa.SuggestedType = string(MapPlaidAccountType(pa.AccountType, pa.AccountSubtype))
			if curBal != nil {
				s := curBal.StringFixed(2)
				pa.CurrentBalance = &s
			}
			if availBal != nil {
				s := availBal.StringFixed(2)
				pa.AvailableBalance = &s
			}
			if it, ok := itemsByID[itemUUID]; ok {
				it.Accounts = append(it.Accounts, pa)
			}
		}
		if err := acctRows.Err(); err != nil {
			return err
		}

		for _, id := range itemOrder {
			resp.Items = append(resp.Items, *itemsByID[id])
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_plaid_status")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) CreateLinkToken(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "plaid_not_configured")
		return
	}

	var req struct {
		ItemID *uuid.UUID `json:"item_id"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_json")
			return
		}
	}

	var wsID uuid.UUID
	var encryptedToken string
	var statusErr string
	var errCode int

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var isDemo bool
		var wsErr error
		wsID, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			errCode = http.StatusForbidden
			statusErr = "plaid_disabled_in_demo"
			return nil
		}

		if req.ItemID != nil && *req.ItemID != uuid.Nil {
			// Update Mode flow: verify ownership and bypass quota checks.
			var itemStatus string
			qErr := tx.QueryRow(r.Context(), `
				SELECT access_token_encrypted, status
				FROM plaid_items
				WHERE id = $1 AND workspace_id = $2
			`, *req.ItemID, wsID).Scan(&encryptedToken, &itemStatus)
			if errors.Is(qErr, pgx.ErrNoRows) {
				errCode = http.StatusNotFound
				statusErr = "plaid_item_not_found"
				return nil
			}
			if qErr != nil {
				return qErr
			}
			if itemStatus == "removed" || strings.TrimSpace(encryptedToken) == "" {
				errCode = http.StatusConflict
				statusErr = "plaid_item_removed"
				return nil
			}
			return nil
		}

		// New Link flow: enforce per-workspace and global Trial quotas.
		var plaidEnabled bool
		var maxAllowed int
		qErr := tx.QueryRow(r.Context(), `
			SELECT plaid_enabled, max_allowed_items
			FROM workspace_plaid_quotas
			WHERE workspace_id = $1
		`, wsID).Scan(&plaidEnabled, &maxAllowed)
		if errors.Is(qErr, pgx.ErrNoRows) || !plaidEnabled {
			errCode = http.StatusForbidden
			statusErr = "plaid_not_enabled_for_workspace"
			return nil
		}
		if qErr != nil {
			return qErr
		}

		var wsActive int
		if err := tx.QueryRow(r.Context(), `
			SELECT COUNT(*)::INT
			FROM plaid_items
			WHERE workspace_id = $1 AND status IN ('active', 'login_required')
		`, wsID).Scan(&wsActive); err != nil {
			return err
		}
		if wsActive >= maxAllowed {
			errCode = http.StatusForbidden
			statusErr = "workspace_plaid_item_quota_reached"
			return nil
		}

		var isTrial bool
		var globalLimit int
		if err := tx.QueryRow(r.Context(), `
			SELECT is_trial_mode, global_item_limit FROM plaid_system_settings WHERE id = 1
		`).Scan(&isTrial, &globalLimit); err != nil {
			return err
		}
		if isTrial {
			var globalActive, lifetimeCreated int
			if err := tx.QueryRow(r.Context(), `
				SELECT active_items_count, lifetime_items_created FROM plaid_global_item_counts()
			`).Scan(&globalActive, &lifetimeCreated); err != nil {
				return err
			}
			if lifetimeCreated >= globalLimit {
				errCode = http.StatusTooManyRequests
				statusErr = "plaid_trial_item_limit_reached"
				return nil
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_prepare_link_token")
		return
	}
	if statusErr != "" {
		writeErr(w, errCode, statusErr)
		return
	}

	linkReq := CreateLinkTokenRequest{
		ClientName:          "Kingdon Finance",
		Language:            "en",
		CountryCodes:        []string{"US"},
		User:                LinkTokenUser{ClientUserID: userID.String()},
		Webhook:             h.cfg.WebhookURL,
		EnableMultiItemLink: false,
	}
	if req.ItemID != nil && *req.ItemID != uuid.Nil {
		accessToken, decErr := h.vault.Decrypt(encryptedToken)
		if decErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed_to_decrypt_plaid_token")
			return
		}
		linkReq.AccessToken = accessToken
	} else {
		linkReq.Products = []string{"transactions"}
	}

	linkResp, err := h.client.CreateLinkToken(r.Context(), linkReq)
	if err != nil {
		slog.Error("Plaid CreateLinkToken failed", "workspace_id", wsID, "error", err)
		writeErr(w, http.StatusBadGateway, "plaid_link_token_failed")
		return
	}

	writeJSON(w, http.StatusOK, linkResp)
}

func (h *Handler) ExchangePublicToken(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "plaid_not_configured")
		return
	}
	if h.vault == nil {
		writeErr(w, http.StatusInternalServerError, "vault_unavailable")
		return
	}

	var req struct {
		PublicToken     string `json:"public_token"`
		InstitutionID   string `json:"institution_id"`
		InstitutionName string `json:"institution_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	req.PublicToken = strings.TrimSpace(req.PublicToken)
	req.InstitutionID = strings.TrimSpace(req.InstitutionID)
	req.InstitutionName = strings.TrimSpace(req.InstitutionName)
	if req.PublicToken == "" || req.InstitutionID == "" || req.InstitutionName == "" {
		writeErr(w, http.StatusBadRequest, "public_token, institution_id, and institution_name are required")
		return
	}

	var wsID uuid.UUID
	reservationID := uuid.New()
	pendingPlaidItemID := "pending:" + reservationID.String()
	var statusErr string
	var errCode int

	// Serialize quota checks & slot reservation before calling Plaid /item/public_token/exchange.
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		if _, lockErr := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtext('plaid_item_quota'))`); lockErr != nil {
			return lockErr
		}
		var isDemo bool
		var wsErr error
		wsID, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			errCode = http.StatusForbidden
			statusErr = "plaid_disabled_in_demo"
			return nil
		}

		var plaidEnabled bool
		var maxAllowed int
		qErr := tx.QueryRow(r.Context(), `
			SELECT plaid_enabled, max_allowed_items
			FROM workspace_plaid_quotas
			WHERE workspace_id = $1
		`, wsID).Scan(&plaidEnabled, &maxAllowed)
		if errors.Is(qErr, pgx.ErrNoRows) || !plaidEnabled {
			errCode = http.StatusForbidden
			statusErr = "plaid_not_enabled_for_workspace"
			return nil
		}
		if qErr != nil {
			return qErr
		}

		var wsActive int
		if err := tx.QueryRow(r.Context(), `
			SELECT COUNT(*)::INT
			FROM plaid_items
			WHERE workspace_id = $1 AND status IN ('active', 'login_required')
		`, wsID).Scan(&wsActive); err != nil {
			return err
		}
		if wsActive >= maxAllowed {
			errCode = http.StatusForbidden
			statusErr = "workspace_plaid_item_quota_reached"
			return nil
		}

		var isTrial bool
		var globalLimit int
		if err := tx.QueryRow(r.Context(), `
			SELECT is_trial_mode, global_item_limit FROM plaid_system_settings WHERE id = 1
		`).Scan(&isTrial, &globalLimit); err != nil {
			return err
		}
		if isTrial {
			var globalActive, lifetimeCreated int
			if err := tx.QueryRow(r.Context(), `
				SELECT active_items_count, lifetime_items_created FROM plaid_global_item_counts()
			`).Scan(&globalActive, &lifetimeCreated); err != nil {
				return err
			}
			if lifetimeCreated >= globalLimit {
				errCode = http.StatusTooManyRequests
				statusErr = "plaid_trial_item_limit_reached"
				return nil
			}
		}

		_, insErr := tx.Exec(r.Context(), `
			INSERT INTO plaid_items (
				id, workspace_id, connected_by_user_id, plaid_item_id,
				access_token_encrypted, institution_id, institution_name, status
			)
			VALUES ($1, $2, $3, $4, '', $5, $6, 'active')
		`, reservationID, wsID, userID, pendingPlaidItemID, req.InstitutionID, req.InstitutionName)
		return insErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_reserve_plaid_slot")
		return
	}
	if statusErr != "" {
		writeErr(w, errCode, statusErr)
		return
	}

	cleanupReservation := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cleanCtx = db.WithWorkspaceID(cleanCtx, wsID)
		_ = db.WithWorkspaceTx(cleanCtx, h.pool, userID, func(tx pgx.Tx) error {
			_, err := tx.Exec(cleanCtx, `
				DELETE FROM plaid_items WHERE id = $1 AND workspace_id = $2 AND plaid_item_id LIKE 'pending:%'
			`, reservationID, wsID)
			return err
		})
	}

	exchangeResp, err := h.client.ExchangePublicToken(r.Context(), req.PublicToken)
	if err != nil {
		cleanupReservation()
		slog.Error("Plaid ExchangePublicToken failed", "workspace_id", wsID, "error", err)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.IsRateLimitExceeded() {
			writeErr(w, http.StatusTooManyRequests, "plaid_rate_limit_exceeded")
			return
		}
		writeErr(w, http.StatusBadGateway, "plaid_exchange_failed")
		return
	}

	encToken, err := h.vault.Encrypt(exchangeResp.AccessToken)
	if err != nil {
		cleanupReservation()
		writeErr(w, http.StatusInternalServerError, "failed_to_encrypt_plaid_token")
		return
	}

	acctsResp, acctErr := h.client.GetAccounts(r.Context(), exchangeResp.AccessToken)
	if acctErr != nil {
		slog.Warn("Plaid GetAccounts failed immediately after exchange; persisting item", "workspace_id", wsID, "error", acctErr)
	}

	var itemView PlaidItemView
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			UPDATE plaid_items
			SET plaid_item_id = $3,
			    access_token_encrypted = $4
			WHERE id = $1 AND workspace_id = $2
			RETURNING id, plaid_item_id, institution_id, institution_name, status,
			          last_synced_at, last_sync_status, last_sync_error, created_at
		`, reservationID, wsID, exchangeResp.ItemID, encToken).Scan(
			&itemView.ID, &itemView.PlaidItemID, &itemView.InstitutionID, &itemView.InstitutionName,
			&itemView.Status, &itemView.LastSyncedAt, &itemView.LastSyncStatus, &itemView.LastSyncError,
			&itemView.CreatedAt,
		); err != nil {
			return err
		}

		itemView.Accounts = []PlaidAccountView{}
		if acctsResp != nil {
			for _, pa := range acctsResp.Accounts {
				var curBal, availBal *decimal.Decimal
				if pa.Balances.Current != nil {
					d := decimal.NewFromFloat(*pa.Balances.Current).Round(2)
					curBal = &d
				}
				if pa.Balances.Available != nil {
					d := decimal.NewFromFloat(*pa.Balances.Available).Round(2)
					availBal = &d
				}
				iso := "USD"
				if pa.Balances.IsoCurrencyCode != nil && strings.TrimSpace(*pa.Balances.IsoCurrencyCode) != "" {
					iso = strings.TrimSpace(*pa.Balances.IsoCurrencyCode)
				}
				var view PlaidAccountView
				if err := tx.QueryRow(r.Context(), `
					INSERT INTO plaid_accounts (
						workspace_id, plaid_item_id, plaid_account_id, name, mask,
						account_type, account_subtype, current_balance, available_balance, iso_currency_code
					)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
					ON CONFLICT (plaid_account_id) DO UPDATE
					SET name = EXCLUDED.name,
					    mask = EXCLUDED.mask,
					    account_type = EXCLUDED.account_type,
					    account_subtype = EXCLUDED.account_subtype,
					    current_balance = EXCLUDED.current_balance,
					    available_balance = EXCLUDED.available_balance,
					    iso_currency_code = EXCLUDED.iso_currency_code,
					    updated_at = NOW()
					RETURNING id, plaid_account_id, budget_account_id, name, mask, account_type, account_subtype, iso_currency_code
				`, wsID, itemView.ID, pa.AccountID, pa.Name, pa.Mask, pa.Type, pa.Subtype,
					curBal, availBal, iso).Scan(
					&view.ID, &view.PlaidAccountID, &view.BudgetAccountID, &view.Name,
					&view.Mask, &view.AccountType, &view.AccountSubtype, &view.IsoCurrencyCode,
				); err != nil {
					return err
				}
				view.SuggestedType = string(MapPlaidAccountType(view.AccountType, view.AccountSubtype))
				if curBal != nil {
					s := curBal.StringFixed(2)
					view.CurrentBalance = &s
				}
				if availBal != nil {
					s := availBal.StringFixed(2)
					view.AvailableBalance = &s
				}
				itemView.Accounts = append(itemView.Accounts, view)
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_persist_plaid_item")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"item":     itemView,
		"accounts": itemView.Accounts,
	})
}

type LinkPlaidAccountInput struct {
	PlaidAccountID      string     `json:"plaid_account_id"`
	BudgetAccountID     *uuid.UUID `json:"budget_account_id,omitempty"`
	ReplaceExistingFeed bool       `json:"replace_existing_feed,omitempty"`
	CutoverDate         *string    `json:"cutover_date,omitempty"`
	Name                string     `json:"name"`
	Type                string     `json:"type"`
	CardMode            string     `json:"card_mode,omitempty"`
}

func (h *Handler) LinkAccounts(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	itemID, err := uuid.Parse(chi.URLParam(r, "itemId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_item_id")
		return
	}

	var req struct {
		Accounts            []LinkPlaidAccountInput `json:"accounts"`
		ReplaceExistingFeed bool                    `json:"replace_existing_feed,omitempty"`
		CutoverDate         *string                 `json:"cutover_date,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Accounts) == 0 {
		writeErr(w, http.StatusBadRequest, "accounts list is required")
		return
	}

	reqCutover, err := account.ParseCutoverDate(req.CutoverDate)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	var wsID uuid.UUID
	var linked []account.Account
	var itemNotFound bool
	var conflictErr string
	var badReqErr string

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var isDemo bool
		var wsErr error
		wsID, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			conflictErr = "plaid_disabled_in_demo"
			return nil
		}

		var itemStatus string
		if err := tx.QueryRow(r.Context(), `
			SELECT status FROM plaid_items WHERE id = $1 AND workspace_id = $2
		`, itemID, wsID).Scan(&itemStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				itemNotFound = true
				return nil
			}
			return err
		}
		if itemStatus == "removed" {
			itemNotFound = true
			return nil
		}

		newlyMapped := false
		for _, m := range req.Accounts {
			plaidAcctID := strings.TrimSpace(m.PlaidAccountID)
			if plaidAcctID == "" {
				return errors.New("plaid_account_id_required")
			}
			accType := account.AccountType(m.Type)
			switch accType {
			case account.Checking, account.Savings, account.Cash, account.CreditCard, account.Investment, account.Loan:
			default:
				return account.ErrInvalidAccountType
			}
			cardMode := account.CCMode(m.CardMode)
			if cardMode == "" {
				cardMode = account.PayInFull
			}
			if accType != account.CreditCard {
				cardMode = account.PayInFull
			}
			isOnBudget := accType != account.Investment && accType != account.Loan

			var paUUID uuid.UUID
			var existingBudgetID *uuid.UUID
			var paName string
			var curBal *decimal.Decimal
			if err := tx.QueryRow(r.Context(), `
				SELECT id, budget_account_id, name, current_balance
				FROM plaid_accounts
				WHERE plaid_item_id = $1 AND plaid_account_id = $2 AND workspace_id = $3
			`, itemID, plaidAcctID, wsID).Scan(&paUUID, &existingBudgetID, &paName, &curBal); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					conflictErr = "plaid_account_not_found"
					return nil
				}
				return err
			}

			acctName := strings.TrimSpace(m.Name)
			if acctName == "" {
				acctName = paName
			}

			var targetBudgetID uuid.UUID
			if m.BudgetAccountID != nil && *m.BudgetAccountID != uuid.Nil {
				targetBudgetID = *m.BudgetAccountID
			} else if existingBudgetID != nil && *existingBudgetID != uuid.Nil {
				targetBudgetID = *existingBudgetID
			}

			mappingCutover, parseErr := account.ParseCutoverDate(m.CutoverDate)
			if parseErr != nil {
				badReqErr = parseErr.Error()
				return nil
			}
			effectiveOverride := reqCutover
			if mappingCutover != nil {
				effectiveOverride = mappingCutover
			}
			replaceFeed := m.ReplaceExistingFeed || req.ReplaceExistingFeed

			var acct account.Account
			if targetBudgetID != uuid.Nil {
				// Link to existing budget account. Reject if already linked to SimpleFIN or
				// another Plaid account unless replace_existing_feed is explicitly enabled.
				var extID *string
				if err := tx.QueryRow(r.Context(), `
					SELECT external_account_id FROM accounts WHERE id = $1 AND workspace_id = $2
				`, targetBudgetID, wsID).Scan(&extID); err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						conflictErr = "budget_account_not_found"
						return nil
					}
					return err
				}
				clearSimpleFIN := extID != nil && *extID != ""
				if clearSimpleFIN && !replaceFeed {
					conflictErr = "account_already_linked_to_simplefin"
					return nil
				}
				var otherPlaid int
				if err := tx.QueryRow(r.Context(), `
					SELECT COUNT(*) FROM plaid_accounts pa
					JOIN plaid_items pi ON pi.id = pa.plaid_item_id
					WHERE pa.budget_account_id = $1 AND pa.id <> $2 AND pa.workspace_id = $3 AND pi.status <> 'removed'
				`, targetBudgetID, paUUID, wsID).Scan(&otherPlaid); err != nil {
					return err
				}
				if otherPlaid > 0 && !replaceFeed {
					conflictErr = "account_already_linked_to_plaid"
					return nil
				}
				if otherPlaid > 0 && replaceFeed {
					if _, err := tx.Exec(r.Context(), `
						UPDATE plaid_accounts SET budget_account_id = NULL, updated_at = NOW()
						WHERE budget_account_id = $1 AND id <> $2 AND workspace_id = $3
					`, targetBudgetID, paUUID, wsID); err != nil {
						return err
					}
				}

				cutoverDate, err := account.ResolveFeedCutoverDate(r.Context(), tx, wsID, targetBudgetID, effectiveOverride)
				if err != nil {
					return err
				}

				if err := tx.QueryRow(r.Context(), `
					UPDATE accounts
					SET external_account_id = CASE WHEN $7 THEN NULL ELSE external_account_id END,
					    name = $2,
					    type = $3,
					    is_on_budget = $4,
					    card_mode = $5,
					    feed_cutover_date = $8,
					    updated_at = NOW()
					WHERE id = $1 AND workspace_id = $6
					RETURNING id, workspace_id, external_account_id, name, type, current_balance,
					          feed_cutover_date, is_on_budget, card_mode, initial_debt_baseline, apr_percentage,
					          statement_due_day, debt_payoff_category_id, created_at, updated_at
				`, targetBudgetID, acctName, string(accType), isOnBudget, string(cardMode), wsID, clearSimpleFIN, cutoverDate).Scan(
					&acct.ID, &acct.WorkspaceID, &acct.ExternalAccountID, &acct.Name, &accType,
					&acct.CurrentBalance, &acct.FeedCutoverDate, &acct.IsOnBudget, &cardMode, &acct.InitialDebtBaseline,
					&acct.APRPercentage, &acct.StatementDueDay, &acct.DebtPayoffCategoryID,
					&acct.CreatedAt, &acct.UpdatedAt,
				); err != nil {
					return err
				}
				acct.Type = accType
				acct.CardMode = cardMode
				acct.SyncProvider = "plaid"
			} else {
				bal := decimal.Zero
				if curBal != nil {
					f, _ := curBal.Float64()
					bal = LedgerBalanceFromPlaid(accType, f)
				}
				cutoverDate := account.ComputeFeedCutoverDate(nil, effectiveOverride)
				acct = account.Account{
					ID:              uuid.New(),
					WorkspaceID:     wsID,
					SyncProvider:    "plaid",
					FeedCutoverDate: cutoverDate,
					Name:            acctName,
					Type:            accType,
					CurrentBalance:  bal,
					IsOnBudget:      isOnBudget,
					CardMode:        cardMode,
				}
				if err := tx.QueryRow(r.Context(), `
					INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget, card_mode, feed_cutover_date)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
					RETURNING created_at, updated_at
				`, acct.ID, acct.WorkspaceID, acct.Name, string(acct.Type),
					acct.CurrentBalance, acct.IsOnBudget, string(acct.CardMode), acct.FeedCutoverDate,
				).Scan(&acct.CreatedAt, &acct.UpdatedAt); err != nil {
					return err
				}
			}

			if existingBudgetID == nil || *existingBudgetID != acct.ID {
				newlyMapped = true
			}
			if _, err := tx.Exec(r.Context(), `
				UPDATE plaid_accounts SET budget_account_id = $2, updated_at = NOW()
				WHERE id = $1 AND workspace_id = $3
			`, paUUID, acct.ID, wsID); err != nil {
				return err
			}
			linked = append(linked, acct)
		}
		if newlyMapped {
			if _, err := tx.Exec(r.Context(), `
				UPDATE plaid_items SET sync_cursor = NULL
				WHERE id = $1 AND workspace_id = $2
			`, itemID, wsID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, account.ErrInvalidAccountType) {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_link_plaid_accounts")
		return
	}
	if badReqErr != "" {
		writeErr(w, http.StatusBadRequest, badReqErr)
		return
	}
	if itemNotFound {
		writeErr(w, http.StatusNotFound, "plaid_item_not_found")
		return
	}
	if conflictErr != "" {
		writeErr(w, http.StatusConflict, conflictErr)
		return
	}

	workflowID := ""
	if h.syncWF != nil {
		wfID, wfErr := h.syncWF.StartItemSync(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}, itemID)
		if wfErr != nil {
			slog.Warn("failed to start initial PlaidSyncWorkflow after account linking", "item_id", itemID, "error", wfErr)
		} else {
			workflowID = wfID
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"workflow_id": workflowID,
		"status":      "accepted",
		"accounts":    linked,
	})
}

func (h *Handler) MarkReconnected(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	itemID, err := uuid.Parse(chi.URLParam(r, "itemId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_item_id")
		return
	}

	var wsID uuid.UUID
	var notFound bool
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, _, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		tag, err := tx.Exec(r.Context(), `
			UPDATE plaid_items
			SET status = 'active',
			    last_sync_status = 'PENDING',
			    last_sync_error = NULL
			WHERE id = $1 AND workspace_id = $2 AND status <> 'removed'
		`, itemID, wsID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			notFound = true
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_mark_reconnected")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "plaid_item_not_found")
		return
	}

	workflowID := ""
	if h.syncWF != nil {
		wfID, wfErr := h.syncWF.StartItemSync(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}, itemID)
		if wfErr != nil {
			slog.Warn("failed to start PlaidSyncWorkflow after reconnect", "item_id", itemID, "error", wfErr)
		} else {
			workflowID = wfID
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": workflowID,
		"status":      "accepted",
	})
}

func (h *Handler) TriggerItemSync(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	itemID, err := uuid.Parse(chi.URLParam(r, "itemId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_item_id")
		return
	}
	if h.syncWF == nil {
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	var wsID uuid.UUID
	var errMsg string
	var errCode int

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var isDemo bool
		var wsErr error
		wsID, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			errCode = http.StatusForbidden
			errMsg = "plaid_disabled_in_demo"
			return nil
		}

		var plaidEnabled bool
		_ = tx.QueryRow(r.Context(), `
			SELECT plaid_enabled FROM workspace_plaid_quotas WHERE workspace_id = $1
		`, wsID).Scan(&plaidEnabled)
		if !plaidEnabled {
			errCode = http.StatusForbidden
			errMsg = "plaid_not_enabled_for_workspace"
			return nil
		}

		var status string
		qErr := tx.QueryRow(r.Context(), `
			SELECT status FROM plaid_items WHERE id = $1 AND workspace_id = $2
		`, itemID, wsID).Scan(&status)
		if errors.Is(qErr, pgx.ErrNoRows) || status == "removed" {
			errCode = http.StatusNotFound
			errMsg = "plaid_item_not_found"
			return nil
		}
		if qErr != nil {
			return qErr
		}
		if status != "active" {
			errCode = http.StatusConflict
			errMsg = "plaid_item_requires_reconnect"
			return nil
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_validate_plaid_sync")
		return
	}
	if errMsg != "" {
		writeErr(w, errCode, errMsg)
		return
	}

	workflowID, err := h.syncWF.StartItemSync(r.Context(), temporalinternal.SyncScope{
		WorkspaceID: wsID,
		UserID:      userID,
	}, itemID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed_to_start_plaid_sync")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": workflowID,
		"status":      "accepted",
	})
}

func (h *Handler) RemoveItem(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	itemID, err := uuid.Parse(chi.URLParam(r, "itemId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_item_id")
		return
	}

	var wsID uuid.UUID
	var encToken string
	var status string
	var notFound bool

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, _, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		qErr := tx.QueryRow(r.Context(), `
			SELECT access_token_encrypted, status
			FROM plaid_items
			WHERE id = $1 AND workspace_id = $2
		`, itemID, wsID).Scan(&encToken, &status)
		if errors.Is(qErr, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		return qErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_lookup_plaid_item")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "plaid_item_not_found")
		return
	}

	if status != "removed" && strings.TrimSpace(encToken) != "" && h.client != nil && h.cfg.Enabled && h.vault != nil {
		if accessToken, decErr := h.vault.Decrypt(encToken); decErr == nil {
			if rmErr := h.client.RemoveItem(r.Context(), accessToken); rmErr != nil {
				var apiErr *APIError
				if !errors.As(rmErr, &apiErr) || !apiErr.IsItemNotFound() {
					if r.URL.Query().Get("force") != "true" {
						slog.Error("Plaid /item/remove failed", "item_id", itemID, "error", rmErr)
						writeErr(w, http.StatusBadGateway, "plaid_remove_item_failed")
						return
					}
				}
			}
		}
	}

	// Soft-delete only so lifetime_items_created stays accurate for Trial cap tracking.
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			UPDATE plaid_accounts SET budget_account_id = NULL, updated_at = NOW()
			WHERE plaid_item_id = $1 AND workspace_id = $2
		`, itemID, wsID); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `
			UPDATE plaid_items
			SET status = 'removed',
			    removed_at = COALESCE(removed_at, NOW()),
			    access_token_encrypted = ''
			WHERE id = $1 AND workspace_id = $2
		`, itemID, wsID)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_remove_plaid_item")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func truncateLogField(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

// LogLinkEvent records structured client-side Plaid Link diagnostics (onExit / onEvent)
// so MFA failures, error codes, and link_session_id values are captured in backend logs.
func (h *Handler) LogLinkEvent(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req struct {
		EventType       string `json:"event_type"`
		EventName       string `json:"event_name"`
		LinkSessionID   string `json:"link_session_id"`
		Status          string `json:"status"`
		InstitutionID   string `json:"institution_id"`
		InstitutionName string `json:"institution_name"`
		ErrorType       string `json:"error_type"`
		ErrorCode       string `json:"error_code"`
		ErrorMessage    string `json:"error_message"`
		DisplayMessage  string `json:"display_message"`
		MFAType         string `json:"mfa_type"`
		RequestID       string `json:"request_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	eventType := strings.ToUpper(truncateLogField(req.EventType, 32))
	if eventType == "" {
		writeErr(w, http.StatusBadRequest, "event_type is required")
		return
	}

	var wsID uuid.UUID
	if err := db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, _, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		return wsErr
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_resolve_workspace")
		return
	}

	attrs := []any{
		"workspace_id", wsID,
		"user_id", userID,
		"event_type", eventType,
		"event_name", truncateLogField(req.EventName, 64),
		"link_session_id", truncateLogField(req.LinkSessionID, 128),
		"status", truncateLogField(req.Status, 64),
		"institution_id", truncateLogField(req.InstitutionID, 64),
		"institution_name", truncateLogField(req.InstitutionName, 128),
		"mfa_type", truncateLogField(req.MFAType, 64),
		"request_id", truncateLogField(req.RequestID, 128),
	}
	errCode := truncateLogField(req.ErrorCode, 128)
	errMsg := truncateLogField(req.ErrorMessage, 512)
	if errCode != "" || errMsg != "" {
		attrs = append(attrs,
			"error_type", truncateLogField(req.ErrorType, 128),
			"error_code", errCode,
			"error_message", errMsg,
			"display_message", truncateLogField(req.DisplayMessage, 512),
		)
		slog.Warn("Plaid Link client exit/error event", attrs...)
	} else {
		slog.Info("Plaid Link client event", attrs...)
	}

	w.WriteHeader(http.StatusNoContent)
}
