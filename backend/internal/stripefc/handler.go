package stripefc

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
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

// SyncWorkflow starts a durable StripeSyncWorkflow for a workspace account without
// introducing an import cycle between internal/stripefc and internal/temporal/workflows.
type SyncWorkflow interface {
	StartAccountSync(ctx context.Context, scope temporalinternal.SyncScope, stripeAccountID uuid.UUID) (string, error)
}

type Handler struct {
	pool   *pgxpool.Pool
	cfg    Config
	client Client
	syncWF SyncWorkflow
}

func NewHandler(pool *pgxpool.Pool, cfg Config, client Client, syncWF SyncWorkflow) *Handler {
	return &Handler{
		pool:   pool,
		cfg:    cfg,
		client: client,
		syncWF: syncWF,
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

type StripeAccountView struct {
	ID                     uuid.UUID        `json:"id"`
	StripeAccountID        string           `json:"stripe_account_id"`
	BudgetAccountID        *uuid.UUID       `json:"budget_account_id"`
	InstitutionName        string           `json:"institution_name"`
	DisplayName            string           `json:"display_name"`
	Last4                  *string          `json:"last4,omitempty"`
	Category               string           `json:"category"`
	Subcategory            string           `json:"subcategory"`
	SuggestedType          string           `json:"suggested_type"`
	Status                 string           `json:"status"`
	SubscribedTransactions bool             `json:"subscribed_transactions"`
	LastSyncedAt           *time.Time       `json:"last_synced_at,omitempty"`
	LastSyncStatus         string           `json:"last_sync_status"`
	LastSyncError          *string          `json:"last_sync_error,omitempty"`
	LastKnownBalance       *decimal.Decimal `json:"last_known_balance,omitempty"`
	LastBalanceAsOf        *time.Time       `json:"last_balance_as_of,omitempty"`
	LastBalanceRefreshedAt *time.Time       `json:"last_balance_refreshed_at,omitempty"`
	CreatedAt              time.Time        `json:"created_at"`
}

type StripeInstitutionGroup struct {
	InstitutionName string              `json:"institution_name"`
	Status          string              `json:"status"`
	Accounts        []StripeAccountView `json:"accounts"`
}

type StripeStatusResponse struct {
	Configured              bool                     `json:"configured"`
	IsDemo                  bool                     `json:"is_demo"`
	StripeEnabled           bool                     `json:"stripe_enabled"`
	StripeMaxConnections    int                      `json:"stripe_max_connections"`
	ActiveInstitutionsCount int                      `json:"active_institutions_count"`
	Institutions            []StripeInstitutionGroup `json:"institutions"`
	Accounts                []StripeAccountView      `json:"accounts"`
}

func resolveWorkspaceAndDemo(ctx context.Context, tx pgx.Tx) (uuid.UUID, string, bool, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return uuid.Nil, "", false, err
	}
	var name string
	var isDemo bool
	if err := tx.QueryRow(ctx, `SELECT name, is_demo FROM workspaces WHERE id = $1`, wsID).Scan(&name, &isDemo); err != nil {
		return uuid.Nil, "", false, err
	}
	return wsID, name, isDemo, nil
}

func statusCountsAgainstCap(status string) bool {
	return status == "active" || status == "upcoming_deactivation"
}

func worstInstitutionStatus(accounts []StripeAccountView) string {
	rank := func(s string) int {
		switch s {
		case "disconnected":
			return 4
		case "deactivated":
			return 3
		case "upcoming_deactivation":
			return 2
		case "active":
			return 1
		default:
			return 0
		}
	}
	best := "active"
	bestRank := 0
	for _, a := range accounts {
		if r := rank(a.Status); r > bestRank {
			best = a.Status
			bestRank = r
		}
	}
	return best
}

func (h *Handler) GetStatus(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	resp := StripeStatusResponse{
		Configured:           h.cfg.Enabled && h.client != nil,
		StripeMaxConnections: 1,
		Institutions:         []StripeInstitutionGroup{},
		Accounts:             []StripeAccountView{},
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, _, isDemo, err := resolveWorkspaceAndDemo(r.Context(), tx)
		if err != nil {
			return err
		}
		resp.IsDemo = isDemo

		err = tx.QueryRow(r.Context(), `
			SELECT stripe_enabled, stripe_max_connections
			FROM workspace_stripe_quotas
			WHERE workspace_id = $1
		`, wsID).Scan(&resp.StripeEnabled, &resp.StripeMaxConnections)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		if isDemo {
			resp.StripeEnabled = false
			return nil
		}

		rows, err := tx.Query(r.Context(), `
			SELECT id, stripe_account_id, budget_account_id, institution_name, display_name,
			       last4, category, subcategory, status, subscribed_transactions,
			       last_synced_at, last_sync_status, last_sync_error,
			       last_known_balance, last_balance_as_of, last_balance_refreshed_at, created_at
			FROM stripe_fc_accounts
			WHERE workspace_id = $1 AND status <> 'removed'
			ORDER BY institution_name ASC, created_at ASC
		`, wsID)
		if err != nil {
			return err
		}
		defer rows.Close()

		activeInsts := make(map[string]struct{})
		var instOrder []string
		byInst := make(map[string]*StripeInstitutionGroup)

		for rows.Next() {
			var av StripeAccountView
			if err := rows.Scan(
				&av.ID, &av.StripeAccountID, &av.BudgetAccountID, &av.InstitutionName,
				&av.DisplayName, &av.Last4, &av.Category, &av.Subcategory, &av.Status,
				&av.SubscribedTransactions, &av.LastSyncedAt, &av.LastSyncStatus,
				&av.LastSyncError,
				&av.LastKnownBalance, &av.LastBalanceAsOf, &av.LastBalanceRefreshedAt,
				&av.CreatedAt,
			); err != nil {
				return err
			}
			av.SuggestedType = string(MapStripeAccountType(av.Category, av.Subcategory))
			resp.Accounts = append(resp.Accounts, av)

			norm := NormalizeInstitutionName(av.InstitutionName)
			if statusCountsAgainstCap(av.Status) {
				activeInsts[norm] = struct{}{}
			}
			grp, ok := byInst[norm]
			if !ok {
				grp = &StripeInstitutionGroup{
					InstitutionName: av.InstitutionName,
					Accounts:        []StripeAccountView{},
				}
				byInst[norm] = grp
				instOrder = append(instOrder, norm)
			}
			grp.Accounts = append(grp.Accounts, av)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		resp.ActiveInstitutionsCount = len(activeInsts)
		for _, norm := range instOrder {
			grp := byInst[norm]
			grp.Status = worstInstitutionStatus(grp.Accounts)
			resp.Institutions = append(resp.Institutions, *grp)
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_stripe_status")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) CreateSession(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe_not_configured")
		return
	}

	var req struct {
		InstitutionName string `json:"institution_name,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	relinkNorm := NormalizeInstitutionName(req.InstitutionName)

	var wsID uuid.UUID
	var wsName string
	var existingCustID string
	var statusErr string
	var errCode int

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var isDemo bool
		var wsErr error
		wsID, wsName, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			errCode = http.StatusForbidden
			statusErr = "stripe_disabled_in_demo"
			return nil
		}

		var stripeEnabled bool
		var maxConn int
		qErr := tx.QueryRow(r.Context(), `
			SELECT stripe_enabled, stripe_max_connections
			FROM workspace_stripe_quotas
			WHERE workspace_id = $1
		`, wsID).Scan(&stripeEnabled, &maxConn)
		if errors.Is(qErr, pgx.ErrNoRows) || !stripeEnabled {
			errCode = http.StatusForbidden
			statusErr = "stripe_not_enabled_for_workspace"
			return nil
		}
		if qErr != nil {
			return qErr
		}

		var activeCount int
		if err := tx.QueryRow(r.Context(), `
			SELECT COALESCE(COUNT(DISTINCT LOWER(TRIM(institution_name))), 0)::INT
			FROM stripe_fc_accounts
			WHERE workspace_id = $1 AND status IN ('active', 'upcoming_deactivation')
		`, wsID).Scan(&activeCount); err != nil {
			return err
		}

		isRelink := false
		if relinkNorm != "" {
			if err := tx.QueryRow(r.Context(), `
				SELECT EXISTS(
					SELECT 1 FROM stripe_fc_accounts
					WHERE workspace_id = $1
					  AND LOWER(TRIM(institution_name)) = $2
					  AND status <> 'removed'
				)
			`, wsID, relinkNorm).Scan(&isRelink); err != nil {
				return err
			}
		}

		if !isRelink && activeCount >= maxConn {
			errCode = http.StatusForbidden
			statusErr = "workspace_stripe_connection_quota_reached"
			return nil
		}

		cErr := tx.QueryRow(r.Context(), `
			SELECT stripe_customer_id FROM workspace_stripe_customers WHERE workspace_id = $1
		`, wsID).Scan(&existingCustID)
		if cErr != nil && !errors.Is(cErr, pgx.ErrNoRows) {
			return cErr
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_prepare_stripe_session")
		return
	}
	if statusErr != "" {
		writeErr(w, errCode, statusErr)
		return
	}

	if existingCustID == "" {
		custID, custErr := h.client.CreateCustomer(r.Context(), wsID, wsName)
		if custErr != nil {
			slog.Error("Stripe CreateCustomer failed", "workspace_id", wsID, "error", custErr)
			writeErr(w, http.StatusBadGateway, "stripe_customer_creation_failed")
			return
		}
		existingCustID = custID
		if dbErr := db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), `
				INSERT INTO workspace_stripe_customers (workspace_id, stripe_customer_id)
				VALUES ($1, $2)
				ON CONFLICT (workspace_id) DO NOTHING
			`, wsID, existingCustID)
			if err != nil {
				return err
			}
			return tx.QueryRow(r.Context(), `
				SELECT stripe_customer_id FROM workspace_stripe_customers WHERE workspace_id = $1
			`, wsID).Scan(&existingCustID)
		}); dbErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed_to_persist_stripe_customer")
			return
		}
	}

	sess, err := h.client.CreateSession(r.Context(), existingCustID)
	if err != nil {
		slog.Error("Stripe CreateSession failed", "workspace_id", wsID, "error", err)
		writeErr(w, http.StatusBadGateway, "stripe_session_creation_failed")
		return
	}

	writeJSON(w, http.StatusOK, sess)
}

func (h *Handler) CompleteLink(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe_not_configured")
		return
	}

	var req struct {
		Accounts []AccountSnapshot `json:"accounts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Accounts) == 0 {
		writeErr(w, http.StatusBadRequest, "accounts list is required")
		return
	}

	incomingInsts := make(map[string]struct{})
	for i := range req.Accounts {
		req.Accounts[i].ID = strings.TrimSpace(req.Accounts[i].ID)
		req.Accounts[i].InstitutionName = strings.TrimSpace(req.Accounts[i].InstitutionName)
		req.Accounts[i].DisplayName = strings.TrimSpace(req.Accounts[i].DisplayName)
		req.Accounts[i].Category = strings.TrimSpace(req.Accounts[i].Category)
		req.Accounts[i].Subcategory = strings.TrimSpace(req.Accounts[i].Subcategory)
		if req.Accounts[i].ID == "" || req.Accounts[i].InstitutionName == "" {
			writeErr(w, http.StatusBadRequest, "account id and institution_name are required")
			return
		}
		if req.Accounts[i].DisplayName == "" {
			req.Accounts[i].DisplayName = req.Accounts[i].InstitutionName
		}
		if req.Accounts[i].Category == "" {
			req.Accounts[i].Category = "cash"
		}
		if req.Accounts[i].Subcategory == "" {
			req.Accounts[i].Subcategory = "checking"
		}
		incomingInsts[NormalizeInstitutionName(req.Accounts[i].InstitutionName)] = struct{}{}
	}

	var persisted []StripeAccountView
	var linkedWorkspaceID uuid.UUID
	var statusErr string
	var errCode int

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, _, isDemo, wsErr := resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		linkedWorkspaceID = wsID
		if isDemo {
			errCode = http.StatusForbidden
			statusErr = "stripe_disabled_in_demo"
			return nil
		}

		if _, lockErr := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtext('stripe_fc_quota:' || $1::text))`, wsID); lockErr != nil {
			return lockErr
		}

		var stripeEnabled bool
		var maxConn int
		qErr := tx.QueryRow(r.Context(), `
			SELECT stripe_enabled, stripe_max_connections
			FROM workspace_stripe_quotas
			WHERE workspace_id = $1
		`, wsID).Scan(&stripeEnabled, &maxConn)
		if errors.Is(qErr, pgx.ErrNoRows) || !stripeEnabled {
			errCode = http.StatusForbidden
			statusErr = "stripe_not_enabled_for_workspace"
			return nil
		}
		if qErr != nil {
			return qErr
		}

		rows, err := tx.Query(r.Context(), `
			SELECT DISTINCT LOWER(TRIM(institution_name)), status
			FROM stripe_fc_accounts
			WHERE workspace_id = $1 AND status <> 'removed'
		`, wsID)
		if err != nil {
			return err
		}
		activeSet := make(map[string]struct{})
		knownSet := make(map[string]struct{})
		for rows.Next() {
			var norm, st string
			if err := rows.Scan(&norm, &st); err != nil {
				rows.Close()
				return err
			}
			knownSet[norm] = struct{}{}
			if statusCountsAgainstCap(st) {
				activeSet[norm] = struct{}{}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		projectedCount := len(activeSet)
		for norm := range incomingInsts {
			if _, ok := activeSet[norm]; !ok {
				if _, isKnown := knownSet[norm]; !isKnown {
					projectedCount++
				} else {
					// Re-activating a disconnected institution counts toward active cap once active.
					projectedCount++
				}
			}
		}
		if projectedCount > maxConn {
			errCode = http.StatusForbidden
			statusErr = "workspace_stripe_connection_quota_reached"
			return nil
		}

		for _, a := range req.Accounts {
			var av StripeAccountView
			if err := tx.QueryRow(r.Context(), `
				INSERT INTO stripe_fc_accounts (
					workspace_id, connected_by_user_id, stripe_account_id,
					institution_name, display_name, last4, category, subcategory,
					status, removed_at, updated_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'active', NULL, NOW())
				ON CONFLICT (stripe_account_id) DO UPDATE
				SET workspace_id = EXCLUDED.workspace_id,
				    connected_by_user_id = EXCLUDED.connected_by_user_id,
				    institution_name = EXCLUDED.institution_name,
				    display_name = EXCLUDED.display_name,
				    last4 = EXCLUDED.last4,
				    category = EXCLUDED.category,
				    subcategory = EXCLUDED.subcategory,
				    status = 'active',
				    removed_at = NULL,
				    last_sync_error = NULL,
				    updated_at = NOW()
				RETURNING id, stripe_account_id, budget_account_id, institution_name, display_name,
				          last4, category, subcategory, status, subscribed_transactions,
				          last_synced_at, last_sync_status, last_sync_error, created_at
			`, wsID, userID, a.ID, a.InstitutionName, a.DisplayName, a.Last4, a.Category, a.Subcategory).Scan(
				&av.ID, &av.StripeAccountID, &av.BudgetAccountID, &av.InstitutionName,
				&av.DisplayName, &av.Last4, &av.Category, &av.Subcategory, &av.Status,
				&av.SubscribedTransactions, &av.LastSyncedAt, &av.LastSyncStatus,
				&av.LastSyncError, &av.CreatedAt,
			); err != nil {
				return err
			}
			av.SuggestedType = string(MapStripeAccountType(av.Category, av.Subcategory))
			persisted = append(persisted, av)
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_persist_stripe_accounts")
		return
	}
	if statusErr != "" {
		writeErr(w, errCode, statusErr)
		return
	}

	for i := range persisted {
		if subErr := h.client.SubscribeTransactions(r.Context(), persisted[i].StripeAccountID); subErr != nil {
			slog.Warn("Stripe SubscribeTransactions failed", "stripe_account_id", persisted[i].StripeAccountID, "error", subErr)
		} else {
			persisted[i].SubscribedTransactions = true
			_ = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
				_, err := tx.Exec(r.Context(), `
					UPDATE stripe_fc_accounts
					SET subscribed_transactions = TRUE, updated_at = NOW()
					WHERE id = $1
				`, persisted[i].ID)
				return err
			})
		}

		snap, balErr := h.client.GetAccountBalance(r.Context(), persisted[i].StripeAccountID)
		if balErr != nil {
			slog.Warn("Stripe GetAccountBalance prefetch failed", "stripe_account_id", persisted[i].StripeAccountID, "error", balErr)
			continue
		}
		if snap != nil {
			bal := snap.LedgerBalance
			asOf := snap.AsOf
			now := time.Now().UTC()
			persisted[i].LastKnownBalance = &bal
			persisted[i].LastBalanceAsOf = &asOf
			persisted[i].LastBalanceRefreshedAt = &now
			_ = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
				if _, err := tx.Exec(r.Context(), `
					UPDATE stripe_fc_accounts
					SET last_known_balance = $2,
					    last_balance_as_of = $3,
					    last_balance_refreshed_at = NOW(),
					    updated_at = NOW()
					WHERE id = $1
				`, persisted[i].ID, bal, asOf); err != nil {
					return err
				}
				_, err := tx.Exec(r.Context(), `
					INSERT INTO stripe_balance_refresh_events (
						workspace_id, stripe_account_id, stripe_fca_id, institution_name, source, unit_cost_cents
					)
					VALUES ($1, $2, $3, $4, 'initial_link', 10)
				`, linkedWorkspaceID, persisted[i].ID, persisted[i].StripeAccountID, persisted[i].InstitutionName)
				return err
			})
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"accounts": persisted,
	})
}

type LinkStripeAccountInput struct {
	StripeAccountID     string     `json:"stripe_account_id"`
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

	var req struct {
		Accounts            []LinkStripeAccountInput `json:"accounts"`
		ReplaceExistingFeed bool                     `json:"replace_existing_feed,omitempty"`
		CutoverDate         *string                  `json:"cutover_date,omitempty"`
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
	var syncIDs []uuid.UUID
	var conflictErr string
	var badReqErr string

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var isDemo bool
		var wsErr error
		wsID, _, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			conflictErr = "stripe_disabled_in_demo"
			return nil
		}

		for _, m := range req.Accounts {
			stripeAcctID := strings.TrimSpace(m.StripeAccountID)
			if stripeAcctID == "" {
				badReqErr = "stripe_account_id_required"
				return nil
			}
			accType := account.AccountType(m.Type)
			switch accType {
			case account.Checking, account.Savings, account.Cash, account.CreditCard, account.Investment, account.Crypto, account.Loan:
			default:
				badReqErr = account.ErrInvalidAccountType.Error()
				return nil
			}
			cardMode := account.CCMode(m.CardMode)
			if cardMode == "" {
				cardMode = account.PayInFull
			}
			if accType != account.CreditCard {
				cardMode = account.PayInFull
			}
			isOnBudget := account.IsOnBudgetType(accType)

			var saUUID uuid.UUID
			var existingBudgetID *uuid.UUID
			var saDisplayName string
			var saStatus string
			var saLastKnownBalance *decimal.Decimal
			if err := tx.QueryRow(r.Context(), `
				SELECT id, budget_account_id, display_name, status, last_known_balance
				FROM stripe_fc_accounts
				WHERE stripe_account_id = $1 AND workspace_id = $2
			`, stripeAcctID, wsID).Scan(&saUUID, &existingBudgetID, &saDisplayName, &saStatus, &saLastKnownBalance); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					conflictErr = "stripe_account_not_found"
					return nil
				}
				return err
			}
			if saStatus == "removed" {
				conflictErr = "stripe_account_removed"
				return nil
			}

			acctName := strings.TrimSpace(m.Name)
			if acctName == "" {
				acctName = saDisplayName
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
					WHERE pa.budget_account_id = $1 AND pa.workspace_id = $2 AND pi.status <> 'removed'
				`, targetBudgetID, wsID).Scan(&otherPlaid); err != nil {
					return err
				}
				if otherPlaid > 0 && !replaceFeed {
					conflictErr = "account_already_linked_to_plaid"
					return nil
				}
				if otherPlaid > 0 && replaceFeed {
					if _, err := tx.Exec(r.Context(), `
						UPDATE plaid_accounts SET budget_account_id = NULL, updated_at = NOW()
						WHERE budget_account_id = $1 AND workspace_id = $2
					`, targetBudgetID, wsID); err != nil {
						return err
					}
				}

				var otherStripe int
				if err := tx.QueryRow(r.Context(), `
					SELECT COUNT(*) FROM stripe_fc_accounts
					WHERE budget_account_id = $1 AND id <> $2 AND workspace_id = $3 AND status <> 'removed'
				`, targetBudgetID, saUUID, wsID).Scan(&otherStripe); err != nil {
					return err
				}
				if otherStripe > 0 && !replaceFeed {
					conflictErr = "account_already_linked_to_stripe"
					return nil
				}
				if otherStripe > 0 && replaceFeed {
					if _, err := tx.Exec(r.Context(), `
						UPDATE stripe_fc_accounts SET budget_account_id = NULL, updated_at = NOW()
						WHERE budget_account_id = $1 AND id <> $2 AND workspace_id = $3
					`, targetBudgetID, saUUID, wsID); err != nil {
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
					    current_balance = CASE
					        WHEN $9::numeric IS NOT NULL AND current_balance = 0 AND NOT EXISTS (
					            SELECT 1 FROM transactions WHERE account_id = $1 AND workspace_id = $6
					        ) THEN $9::numeric
					        ELSE current_balance
					    END,
					    updated_at = NOW()
					WHERE id = $1 AND workspace_id = $6
					RETURNING id, workspace_id, external_account_id, name, type, current_balance,
					          feed_cutover_date, is_on_budget, card_mode, initial_debt_baseline, apr_percentage,
					          statement_due_day, debt_payoff_category_id, created_at, updated_at
				`, targetBudgetID, acctName, string(accType), isOnBudget, string(cardMode), wsID, clearSimpleFIN, cutoverDate, saLastKnownBalance).Scan(
					&acct.ID, &acct.WorkspaceID, &acct.ExternalAccountID, &acct.Name, &accType,
					&acct.CurrentBalance, &acct.FeedCutoverDate, &acct.IsOnBudget, &cardMode, &acct.InitialDebtBaseline,
					&acct.APRPercentage, &acct.StatementDueDay, &acct.DebtPayoffCategoryID,
					&acct.CreatedAt, &acct.UpdatedAt,
				); err != nil {
					return err
				}
				acct.Type = accType
				acct.CardMode = cardMode
				acct.SyncProvider = "stripe"
			} else {
				newID := uuid.New()
				initialBal := decimal.Zero
				if saLastKnownBalance != nil {
					initialBal = *saLastKnownBalance
				}
				if err := tx.QueryRow(r.Context(), `
					INSERT INTO accounts (
						id, workspace_id, external_account_id, name, type, current_balance,
						is_on_budget, card_mode, initial_debt_baseline, apr_percentage
					)
					VALUES ($1, $2, NULL, $3, $4, $5, $6, $7, 0, 0)
					RETURNING id, workspace_id, external_account_id, name, type, current_balance,
					          feed_cutover_date, is_on_budget, card_mode, initial_debt_baseline, apr_percentage,
					          statement_due_day, debt_payoff_category_id, created_at, updated_at
				`, newID, wsID, acctName, string(accType), initialBal, isOnBudget, string(cardMode)).Scan(
					&acct.ID, &acct.WorkspaceID, &acct.ExternalAccountID, &acct.Name, &accType,
					&acct.CurrentBalance, &acct.FeedCutoverDate, &acct.IsOnBudget, &cardMode, &acct.InitialDebtBaseline,
					&acct.APRPercentage, &acct.StatementDueDay, &acct.DebtPayoffCategoryID,
					&acct.CreatedAt, &acct.UpdatedAt,
				); err != nil {
					return err
				}
				acct.Type = accType
				acct.CardMode = cardMode
				acct.SyncProvider = "stripe"
			}

			if _, err := tx.Exec(r.Context(), `
				UPDATE stripe_fc_accounts
				SET budget_account_id = $1, updated_at = NOW()
				WHERE id = $2 AND workspace_id = $3
			`, acct.ID, saUUID, wsID); err != nil {
				return err
			}

			linked = append(linked, acct)
			syncIDs = append(syncIDs, saUUID)
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_link_stripe_accounts")
		return
	}
	if badReqErr != "" {
		writeErr(w, http.StatusBadRequest, badReqErr)
		return
	}
	if conflictErr != "" {
		writeErr(w, http.StatusConflict, conflictErr)
		return
	}

	var wfIDs []string
	if h.syncWF != nil {
		for _, sid := range syncIDs {
			wfID, wfErr := h.syncWF.StartAccountSync(r.Context(), temporalinternal.SyncScope{
				WorkspaceID: wsID,
				UserID:      userID,
			}, sid)
			if wfErr != nil {
				slog.Warn("failed to start StripeSyncWorkflow after link", "stripe_account_id", sid, "error", wfErr)
				continue
			}
			wfIDs = append(wfIDs, wfID)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":     linked,
		"workflow_ids": wfIDs,
	})
}

func (h *Handler) TriggerAccountSync(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe_not_configured")
		return
	}
	if h.syncWF == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe_sync_unavailable")
		return
	}

	acctUUID, err := uuid.Parse(chi.URLParam(r, "accountId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_account_id")
		return
	}

	var wsID uuid.UUID
	var statusErr string
	var errCode int

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var isDemo bool
		var wsErr error
		wsID, _, isDemo, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if isDemo {
			errCode = http.StatusForbidden
			statusErr = "stripe_disabled_in_demo"
			return nil
		}

		var saStatus string
		var budgetID *uuid.UUID
		if qErr := tx.QueryRow(r.Context(), `
			SELECT status, budget_account_id
			FROM stripe_fc_accounts
			WHERE id = $1 AND workspace_id = $2
		`, acctUUID, wsID).Scan(&saStatus, &budgetID); qErr != nil {
			if errors.Is(qErr, pgx.ErrNoRows) {
				errCode = http.StatusNotFound
				statusErr = "stripe_account_not_found"
				return nil
			}
			return qErr
		}
		if saStatus == "removed" || saStatus == "disconnected" || saStatus == "deactivated" {
			errCode = http.StatusConflict
			statusErr = "stripe_account_requires_relink"
			return nil
		}
		if budgetID == nil {
			errCode = http.StatusConflict
			statusErr = "stripe_account_not_mapped"
			return nil
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_trigger_stripe_sync")
		return
	}
	if statusErr != "" {
		writeErr(w, errCode, statusErr)
		return
	}

	wfID, wfErr := h.syncWF.StartAccountSync(r.Context(), temporalinternal.SyncScope{
		WorkspaceID: wsID,
		UserID:      userID,
	}, acctUUID)
	if wfErr != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_start_stripe_sync_workflow")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": wfID,
	})
}

func (h *Handler) RemoveAccount(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	acctUUID, err := uuid.Parse(chi.URLParam(r, "accountId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_account_id")
		return
	}

	var wsID uuid.UUID
	var fcaID, saStatus string
	var notFound bool

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, _, _, wsErr = resolveWorkspaceAndDemo(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		qErr := tx.QueryRow(r.Context(), `
			SELECT stripe_account_id, status
			FROM stripe_fc_accounts
			WHERE id = $1 AND workspace_id = $2
		`, acctUUID, wsID).Scan(&fcaID, &saStatus)
		if errors.Is(qErr, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		return qErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_lookup_stripe_account")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "stripe_account_not_found")
		return
	}

	if saStatus != "removed" && h.client != nil && h.cfg.Enabled {
		if unsubErr := h.client.UnsubscribeTransactions(r.Context(), fcaID); unsubErr != nil {
			slog.Warn("Stripe UnsubscribeTransactions failed during remove", "stripe_account_id", fcaID, "error", unsubErr)
		}
		if discErr := h.client.DisconnectAccount(r.Context(), fcaID); discErr != nil {
			if r.URL.Query().Get("force") != "true" {
				slog.Error("Stripe DisconnectAccount failed", "stripe_account_id", fcaID, "error", discErr)
				writeErr(w, http.StatusBadGateway, "stripe_disconnect_failed")
				return
			}
			slog.Warn("Stripe DisconnectAccount failed; force=true removing locally", "stripe_account_id", fcaID, "error", discErr)
		}
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `
			UPDATE stripe_fc_accounts
			SET budget_account_id = NULL,
			    status = 'removed',
			    subscribed_transactions = FALSE,
			    removed_at = COALESCE(removed_at, NOW()),
			    updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, acctUUID, wsID)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_remove_stripe_account")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
