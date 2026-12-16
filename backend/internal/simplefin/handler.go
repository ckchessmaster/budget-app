package simplefin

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
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

// ClaimWorkflow starts the durable SimpleFIN claim for a workspace and returns its
// workflow id.
//
// It is an interface rather than a direct call into the Temporal packages because the
// claim activities import this package for its client; importing them back would close a
// cycle. The server wires the concrete starter in.
type ClaimWorkflow interface {
	Start(ctx context.Context, scope temporalinternal.SyncScope) (string, error)
	Discover(ctx context.Context, scope temporalinternal.SyncScope) (string, error)
	Probe(ctx context.Context, scope temporalinternal.SyncScope, opts ProbeOptions) (string, error)
}

type ClaimTokenRequest struct {
	SetupToken string `json:"setup_token"`
}

type LinkAccountMapping struct {
	ExternalAccountID   string     `json:"external_account_id"`
	BudgetAccountID     *uuid.UUID `json:"budget_account_id,omitempty"`
	ReplaceExistingFeed bool       `json:"replace_existing_feed,omitempty"`
	CutoverDate         *string    `json:"cutover_date,omitempty"`
	Name                string     `json:"name"`
	Type                string     `json:"type"`
	CardMode            string     `json:"card_mode,omitempty"`
	Balance             string     `json:"balance,omitempty"`
	IsOnBudget          *bool      `json:"is_on_budget,omitempty"`
	OrgName             string     `json:"org_name,omitempty"`
	OrgDomain           string     `json:"org_domain,omitempty"`
}

type LinkRollupWallet struct {
	ExternalAccountID string `json:"external_account_id"`
	Name              string `json:"name,omitempty"`
	Currency          string `json:"currency,omitempty"`
	Balance           string `json:"balance,omitempty"`
}

type LinkRollupMapping struct {
	BudgetAccountID    *uuid.UUID         `json:"budget_account_id,omitempty"`
	Name               string             `json:"name"`
	Type               string             `json:"type"`
	CardMode           string             `json:"card_mode,omitempty"`
	OrgName            string             `json:"org_name,omitempty"`
	OrgDomain          string             `json:"org_domain,omitempty"`
	AutoEnrollOrgKey   *string            `json:"auto_enroll_org_key,omitempty"`
	BalanceOnly        bool               `json:"balance_only"`
	ExternalAccountIDs []string           `json:"external_account_ids,omitempty"`
	Wallets            []LinkRollupWallet `json:"wallets,omitempty"`
	IgnoredAccountIDs  []string           `json:"ignored_account_ids,omitempty"`
	CutoverDate        *string            `json:"cutover_date,omitempty"`
}

type LinkAccountsRequest struct {
	Accounts            []LinkAccountMapping `json:"accounts"`
	Rollups             []LinkRollupMapping  `json:"rollups,omitempty"`
	ReplaceExistingFeed bool                 `json:"replace_existing_feed,omitempty"`
	CutoverDate         *string              `json:"cutover_date,omitempty"`
}

// Handler owns the SimpleFIN HTTP surface. It deliberately holds no simplefin.Client:
// nothing in a request path may dial a bank. The only outbound work here is starting a
// workflow.
type Handler struct {
	pool  *pgxpool.Pool
	vault crypto.Vault
	claim ClaimWorkflow
}

func NewHandler(pool *pgxpool.Pool, vault crypto.Vault, claim ClaimWorkflow) *Handler {
	return &Handler{
		pool:  pool,
		vault: vault,
		claim: claim,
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

// ClaimToken stages a SimpleFIN setup token and starts the workflow that exchanges it.
//
// It used to claim the token and fetch the account list inline, against a 30-second HTTP
// client. That meant the browser held a request open for as long as the bank took, a
// failure after a successful claim left a spent token with nothing retrying it, and a 429
// was handed straight to the user to click again. Now this returns 202 with a workflow id
// and the caller polls the shared status endpoint, so the bank can take as long as it
// needs and the retry happens with the bank's own Retry-After.
func (h *Handler) ClaimToken(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req ClaimTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.SetupToken) == "" {
		writeErr(w, http.StatusBadRequest, "setup_token is required")
		return
	}
	if h.claim == nil {
		slog.Error("simplefin claim requested but no workflow starter is configured")
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		wsID, txErr = db.ActiveWorkspaceID(r.Context(), tx)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusNotFound, "workspace_not_found")
		return
	}

	// The setup token never travels as a workflow argument: Temporal records inputs in
	// history, which operators can read and which outlives the token. It is sealed here
	// and picked up by the worker from this row instead.
	sealed, err := h.vault.Encrypt(strings.TrimSpace(req.SetupToken))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_encrypt_credentials")
		return
	}

	// Staging leaves encrypted_access_url alone on purpose. A claim that never completes
	// therefore costs nothing: the workspace keeps whatever connection it already had,
	// and the demo status check still reports it as disconnected until an access URL lands.
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `
			INSERT INTO simplefin_connections (workspace_id, encrypted_claim_token, pending_claim_token)
			VALUES ($1, $2, $2)
			ON CONFLICT (workspace_id) DO UPDATE
			SET pending_claim_token = EXCLUDED.pending_claim_token
		`, wsID, sealed)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_stage_connection")
		return
	}

	workflowID, err := h.claim.Start(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
	if err != nil {
		slog.Error("failed to start simplefin claim workflow",
			"workspace_id", wsID, "error", err)
		// The staged token is inert, but leaving it behind would make the next claim look
		// like a retry of this one. Best-effort cleanup on a context the request cannot
		// cancel.
		clearCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if clearErr := db.WithWorkspaceTx(clearCtx, h.pool, userID, func(tx pgx.Tx) error {
			_, err := tx.Exec(clearCtx, `
				UPDATE simplefin_connections SET pending_claim_token = NULL
				WHERE workspace_id = $1
			`, wsID)
			return err
		}); clearErr != nil {
			slog.Warn("failed to clear staged simplefin claim token",
				"workspace_id", wsID, "error", clearErr)
		}
		writeErr(w, http.StatusBadGateway, "failed_to_start_claim")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": workflowID,
		"status":      "accepted",
	})
}

// DiscoverAccounts starts a durable workflow to fetch accounts from an already-connected
// SimpleFIN Bridge without claiming a new setup token.
func (h *Handler) DiscoverAccounts(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.claim == nil {
		slog.Error("simplefin discover requested but no workflow starter is configured")
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	var wsID uuid.UUID
	var hasConnection bool
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		wsID, txErr = db.ActiveWorkspaceID(r.Context(), tx)
		if txErr != nil {
			return txErr
		}
		var accessURL *string
		txErr = tx.QueryRow(r.Context(), `
			SELECT encrypted_access_url
			FROM simplefin_connections
			WHERE workspace_id = $1
		`, wsID).Scan(&accessURL)
		if errors.Is(txErr, pgx.ErrNoRows) {
			return nil
		}
		if txErr != nil {
			return txErr
		}
		hasConnection = accessURL != nil && *accessURL != ""
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusNotFound, "workspace_not_found")
		return
	}
	if !hasConnection {
		writeErr(w, http.StatusNotFound, "simplefin_not_connected")
		return
	}

	workflowID, err := h.claim.Discover(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
	if err != nil {
		slog.Error("failed to start simplefin discover workflow",
			"workspace_id", wsID, "error", err)
		writeErr(w, http.StatusBadGateway, "failed_to_start_discover")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": workflowID,
		"status":      "accepted",
	})
}

func (h *Handler) LinkAccounts(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req LinkAccountsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (len(req.Accounts) == 0 && len(req.Rollups) == 0) {
		writeErr(w, http.StatusBadRequest, "accounts or rollups list is required")
		return
	}

	reqCutover, err := account.ParseCutoverDate(req.CutoverDate)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	var linked []account.Account
	var conflictErr string
	var notFoundErr string
	var badReqErr string
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, err := db.ActiveWorkspaceID(r.Context(), tx)
		if err != nil {
			return err
		}

		for _, m := range req.Accounts {
			extID := strings.TrimSpace(m.ExternalAccountID)
			if extID == "" {
				badReqErr = "external_account_id is required"
				return nil
			}
			accType := account.AccountType(m.Type)
			switch accType {
			case account.Checking, account.Savings, account.Cash, account.CreditCard, account.Investment, account.Crypto, account.Loan:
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

			isOnBudget := account.IsOnBudgetType(accType)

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

			bal := decimal.Zero
			if m.Balance != "" {
				if parsed, err := decimal.NewFromString(m.Balance); err == nil {
					bal = parsed.Round(2)
				}
			}

			if m.BudgetAccountID != nil && *m.BudgetAccountID != uuid.Nil {
				targetID := *m.BudgetAccountID
				var conflictAccountID uuid.UUID
				dupErr := tx.QueryRow(r.Context(), `
					SELECT id FROM accounts
					WHERE workspace_id = $1 AND external_account_id = $2 AND id <> $3
				`, wsID, extID, targetID).Scan(&conflictAccountID)
				if dupErr == nil {
					conflictErr = "external_account_already_linked"
					return nil
				} else if !errors.Is(dupErr, pgx.ErrNoRows) {
					return dupErr
				}

				var existingExt *string
				var existingName string
				qErr := tx.QueryRow(r.Context(), `
					SELECT external_account_id, name
					FROM accounts
					WHERE id = $1 AND workspace_id = $2
				`, targetID, wsID).Scan(&existingExt, &existingName)
				if errors.Is(qErr, pgx.ErrNoRows) {
					notFoundErr = "budget_account_not_found"
					return nil
				}
				if qErr != nil {
					return qErr
				}

				var activePlaidCount int
				if err := tx.QueryRow(r.Context(), `
					SELECT COUNT(*)
					FROM plaid_accounts pa
					JOIN plaid_items pi ON pi.id = pa.plaid_item_id
					WHERE pa.budget_account_id = $1 AND pa.workspace_id = $2 AND pi.status <> 'removed'
				`, targetID, wsID).Scan(&activePlaidCount); err != nil {
					return err
				}
				if activePlaidCount > 0 && !replaceFeed {
					conflictErr = "account_already_linked_to_plaid"
					return nil
				}
				if existingExt != nil && *existingExt != "" && *existingExt != extID && !replaceFeed {
					conflictErr = "account_already_linked_to_simplefin"
					return nil
				}
				if activePlaidCount > 0 {
					if _, err := tx.Exec(r.Context(), `
						UPDATE plaid_accounts
						SET budget_account_id = NULL, updated_at = NOW()
						WHERE budget_account_id = $1 AND workspace_id = $2
					`, targetID, wsID); err != nil {
						return err
					}
				}

				cutoverDate, err := account.ResolveFeedCutoverDate(r.Context(), tx, wsID, targetID, effectiveOverride)
				if err != nil {
					return err
				}
				acctName := strings.TrimSpace(m.Name)
				if acctName == "" {
					acctName = existingName
				}

				var acct account.Account
				if err := tx.QueryRow(r.Context(), `
					UPDATE accounts
					SET external_account_id = $2,
					    name = $3,
					    type = $4,
					    is_on_budget = $5,
					    card_mode = $6,
					    feed_cutover_date = $7,
					    updated_at = NOW()
					WHERE id = $1 AND workspace_id = $8
					RETURNING id, workspace_id, external_account_id, name, type, current_balance,
					          feed_cutover_date, is_on_budget, card_mode, initial_debt_baseline,
					          apr_percentage, statement_due_day, debt_payoff_category_id, created_at, updated_at
				`, targetID, extID, acctName, string(accType), isOnBudget, string(cardMode), cutoverDate, wsID).Scan(
					&acct.ID, &acct.WorkspaceID, &acct.ExternalAccountID, &acct.Name, &accType,
					&acct.CurrentBalance, &acct.FeedCutoverDate, &acct.IsOnBudget, &cardMode,
					&acct.InitialDebtBaseline, &acct.APRPercentage, &acct.StatementDueDay,
					&acct.DebtPayoffCategoryID, &acct.CreatedAt, &acct.UpdatedAt,
				); err != nil {
					return err
				}
				acct.Type = accType
				acct.CardMode = cardMode
				acct.SyncProvider = "simplefin"
				if err := upsertSimpleFINLink(r.Context(), tx, wsID, acct.ID, extID, acctName, m.OrgDomain, m.OrgName, "USD", bal); err != nil {
					return err
				}
				linked = append(linked, acct)
				continue
			}

			var existingID uuid.UUID
			err := tx.QueryRow(r.Context(), `
				SELECT id FROM accounts WHERE workspace_id = $1 AND external_account_id = $2
			`, wsID, extID).Scan(&existingID)

			if errors.Is(err, pgx.ErrNoRows) {
				cutoverDate := account.ComputeFeedCutoverDate(nil, effectiveOverride)
				acct := account.Account{
					ID:                uuid.New(),
					WorkspaceID:       wsID,
					ExternalAccountID: &extID,
					SyncProvider:      "simplefin",
					FeedCutoverDate:   cutoverDate,
					Name:              m.Name,
					Type:              accType,
					CurrentBalance:    bal,
					IsOnBudget:        isOnBudget,
					CardMode:          cardMode,
				}
				if err := tx.QueryRow(r.Context(), `
					INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance, is_on_budget, card_mode, feed_cutover_date)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
					RETURNING created_at, updated_at
				`, acct.ID, acct.WorkspaceID, acct.ExternalAccountID, acct.Name, string(acct.Type),
					acct.CurrentBalance, acct.IsOnBudget, string(acct.CardMode), acct.FeedCutoverDate,
				).Scan(&acct.CreatedAt, &acct.UpdatedAt); err != nil {
					return err
				}
				if err := upsertSimpleFINLink(r.Context(), tx, wsID, acct.ID, extID, m.Name, m.OrgDomain, m.OrgName, "USD", bal); err != nil {
					return err
				}
				linked = append(linked, acct)
			} else if err != nil {
				return err
			} else {
				cutoverDate := account.ComputeFeedCutoverDate(nil, effectiveOverride)
				var acct account.Account
				acct = account.Account{
					ID:                existingID,
					WorkspaceID:       wsID,
					ExternalAccountID: &extID,
					SyncProvider:      "simplefin",
					Name:              m.Name,
					Type:              accType,
					CurrentBalance:    bal,
					IsOnBudget:        isOnBudget,
					CardMode:          cardMode,
				}
				if err := tx.QueryRow(r.Context(), `
					UPDATE accounts
					SET name = $2, type = $3, is_on_budget = $4, card_mode = $5,
					    feed_cutover_date = COALESCE($6, feed_cutover_date), updated_at = NOW()
					WHERE id = $1
					RETURNING current_balance, feed_cutover_date, created_at, updated_at
				`, existingID, m.Name, string(accType), isOnBudget, string(cardMode), cutoverDate).Scan(
					&acct.CurrentBalance, &acct.FeedCutoverDate, &acct.CreatedAt, &acct.UpdatedAt,
				); err != nil {
					return err
				}
				if err := upsertSimpleFINLink(r.Context(), tx, wsID, acct.ID, extID, m.Name, m.OrgDomain, m.OrgName, "USD", bal); err != nil {
					return err
				}
				linked = append(linked, acct)
			}
		}

		for _, ru := range req.Rollups {
			wallets := collectRollupWallets(ru)
			var orgKey *string
			if ru.AutoEnrollOrgKey != nil {
				if k := strings.ToLower(strings.TrimSpace(*ru.AutoEnrollOrgKey)); k != "" {
					orgKey = &k
				}
			}
			if len(wallets) == 0 && orgKey == nil {
				badReqErr = "rollup requires external_account_ids/wallets or auto_enroll_org_key"
				return nil
			}
			acctName := strings.TrimSpace(ru.Name)
			if acctName == "" {
				badReqErr = "rollup name is required"
				return nil
			}
			accType := account.AccountType(ru.Type)
			switch accType {
			case account.Checking, account.Savings, account.Cash, account.CreditCard, account.Investment, account.Crypto, account.Loan:
			default:
				return account.ErrInvalidAccountType
			}
			cardMode := account.CCMode(ru.CardMode)
			if cardMode == "" {
				cardMode = account.PayInFull
			}
			if accType != account.CreditCard {
				cardMode = account.PayInFull
			}
			isOnBudget := account.IsOnBudgetType(accType)

			mappingCutover, parseErr := account.ParseCutoverDate(ru.CutoverDate)
			if parseErr != nil {
				badReqErr = parseErr.Error()
				return nil
			}
			effectiveOverride := reqCutover
			if mappingCutover != nil {
				effectiveOverride = mappingCutover
			}

			var targetID uuid.UUID
			if ru.BudgetAccountID != nil && *ru.BudgetAccountID != uuid.Nil {
				targetID = *ru.BudgetAccountID
				if orgKey != nil {
					var conflictID uuid.UUID
					dupErr := tx.QueryRow(r.Context(), `
						SELECT id FROM accounts
						WHERE workspace_id = $1 AND simplefin_org_key = $2 AND id <> $3
					`, wsID, *orgKey, targetID).Scan(&conflictID)
					if dupErr == nil {
						conflictErr = "org_key_already_linked"
						return nil
					} else if !errors.Is(dupErr, pgx.ErrNoRows) {
						return dupErr
					}
				}
				cutoverDate, err := account.ResolveFeedCutoverDate(r.Context(), tx, wsID, targetID, effectiveOverride)
				if err != nil {
					return err
				}
				tag, err := tx.Exec(r.Context(), `
					UPDATE accounts
					SET name = $3,
					    type = $4,
					    is_on_budget = $5,
					    card_mode = $6,
					    simplefin_org_key = $7,
					    simplefin_balance_only = $8,
					    feed_cutover_date = $9,
					    updated_at = NOW()
					WHERE id = $1 AND workspace_id = $2
				`, targetID, wsID, acctName, string(accType), isOnBudget, string(cardMode), orgKey, ru.BalanceOnly, cutoverDate)
				if err != nil {
					return err
				}
				if tag.RowsAffected() == 0 {
					notFoundErr = "budget_account_not_found"
					return nil
				}
			} else {
				if orgKey != nil {
					err := tx.QueryRow(r.Context(), `
						SELECT id FROM accounts
						WHERE workspace_id = $1 AND simplefin_org_key = $2
					`, wsID, *orgKey).Scan(&targetID)
					if err != nil && !errors.Is(err, pgx.ErrNoRows) {
						return err
					}
				}
				if targetID == uuid.Nil {
					targetID = uuid.New()
					cutoverDate := account.ComputeFeedCutoverDate(nil, effectiveOverride)
					if _, err := tx.Exec(r.Context(), `
						INSERT INTO accounts (
							id, workspace_id, external_account_id, name, type, current_balance,
							is_on_budget, card_mode, feed_cutover_date,
							simplefin_org_key, simplefin_balance_only
						)
						VALUES ($1, $2, NULL, $3, $4, 0.00, $5, $6, $7, $8, $9)
					`, targetID, wsID, acctName, string(accType), isOnBudget, string(cardMode),
						cutoverDate, orgKey, ru.BalanceOnly,
					); err != nil {
						return err
					}
				} else {
					cutoverDate, err := account.ResolveFeedCutoverDate(r.Context(), tx, wsID, targetID, effectiveOverride)
					if err != nil {
						return err
					}
					if _, err := tx.Exec(r.Context(), `
						UPDATE accounts
						SET name = $3,
						    type = $4,
						    is_on_budget = $5,
						    card_mode = $6,
						    simplefin_balance_only = $7,
						    feed_cutover_date = $8,
						    updated_at = NOW()
						WHERE id = $1 AND workspace_id = $2
					`, targetID, wsID, acctName, string(accType), isOnBudget, string(cardMode), ru.BalanceOnly, cutoverDate); err != nil {
						return err
					}
				}
			}

			for _, w := range wallets {
				wBal := decimal.Zero
				if w.Balance != "" {
					if parsed, err := decimal.NewFromString(w.Balance); err == nil {
						wBal = parsed.Round(2)
					}
				}
				curr := strings.TrimSpace(w.Currency)
				if curr == "" {
					curr = "USD"
				}
				wName := strings.TrimSpace(w.Name)
				if wName == "" {
					wName = w.ExternalAccountID
				}
				if err := upsertSimpleFINLink(r.Context(), tx, wsID, targetID, w.ExternalAccountID, wName, ru.OrgDomain, ru.OrgName, curr, wBal); err != nil {
					return err
				}
			}

			ignoredOrgKey := NormalizeOrgKey(ru.OrgDomain, ru.OrgName)
			for _, igID := range ru.IgnoredAccountIDs {
				igID = strings.TrimSpace(igID)
				if igID == "" {
					continue
				}
				if _, err := tx.Exec(r.Context(), `
					INSERT INTO simplefin_ignored_accounts (workspace_id, external_account_id, org_key)
					VALUES ($1, $2, $3)
					ON CONFLICT (workspace_id, external_account_id) DO NOTHING
				`, wsID, igID, ignoredOrgKey); err != nil {
					return err
				}
			}

			var summedBal decimal.Decimal
			if err := tx.QueryRow(r.Context(), `
				SELECT COALESCE(SUM(last_balance), 0.00)
				FROM simplefin_account_links
				WHERE workspace_id = $1 AND budget_account_id = $2
			`, wsID, targetID).Scan(&summedBal); err != nil {
				return err
			}

			var acct account.Account
			var accTypeStr, cardModeStr string
			if err := tx.QueryRow(r.Context(), `
				UPDATE accounts
				SET current_balance = $3, updated_at = NOW()
				WHERE id = $1 AND workspace_id = $2
				RETURNING id, workspace_id, external_account_id, name, type, current_balance,
				          feed_cutover_date, is_on_budget, card_mode, initial_debt_baseline,
				          apr_percentage, statement_due_day, debt_payoff_category_id,
				          simplefin_org_key, simplefin_balance_only, created_at, updated_at
			`, targetID, wsID, summedBal.Round(2)).Scan(
				&acct.ID, &acct.WorkspaceID, &acct.ExternalAccountID, &acct.Name, &accTypeStr,
				&acct.CurrentBalance, &acct.FeedCutoverDate, &acct.IsOnBudget, &cardModeStr,
				&acct.InitialDebtBaseline, &acct.APRPercentage, &acct.StatementDueDay,
				&acct.DebtPayoffCategoryID, &acct.SimpleFINOrgKey, &acct.SimpleFINBalanceOnly,
				&acct.CreatedAt, &acct.UpdatedAt,
			); err != nil {
				return err
			}
			acct.Type = account.AccountType(accTypeStr)
			acct.CardMode = account.CCMode(cardModeStr)
			acct.SyncProvider = "simplefin"
			if err := tx.QueryRow(r.Context(), `
				SELECT COUNT(*)::int, COALESCE(ARRAY_AGG(external_account_id ORDER BY external_account_id), ARRAY[]::TEXT[])
				FROM simplefin_account_links
				WHERE workspace_id = $1 AND budget_account_id = $2
			`, wsID, targetID).Scan(&acct.SimpleFINLinkedCount, &acct.SimpleFINExternalIDs); err != nil {
				return err
			}
			linked = append(linked, acct)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, account.ErrInvalidAccountType) {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_link_accounts")
		return
	}
	if badReqErr != "" {
		writeErr(w, http.StatusBadRequest, badReqErr)
		return
	}
	if notFoundErr != "" {
		writeErr(w, http.StatusNotFound, notFoundErr)
		return
	}
	if conflictErr != "" {
		writeErr(w, http.StatusConflict, conflictErr)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"accounts": linked})
}

func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	unlinkAccounts := r.URL.Query().Get("unlink_accounts") == "true"

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, err := db.ActiveWorkspaceID(r.Context(), tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `
			DELETE FROM simplefin_connections WHERE workspace_id = $1
		`, wsID); err != nil {
			return err
		}
		if unlinkAccounts {
			if _, err := tx.Exec(r.Context(), `
				DELETE FROM simplefin_account_links WHERE workspace_id = $1
			`, wsID); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `
				DELETE FROM simplefin_ignored_accounts WHERE workspace_id = $1
			`, wsID); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `
				UPDATE accounts
				SET external_account_id = NULL,
				    simplefin_org_key = NULL,
				    simplefin_balance_only = FALSE,
				    updated_at = NOW()
				WHERE workspace_id = $1
			`, wsID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_disconnect_simplefin")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func upsertSimpleFINLink(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	budgetAccountID uuid.UUID,
	externalAccountID string,
	externalName string,
	orgDomain string,
	orgName string,
	currency string,
	balance decimal.Decimal,
) error {
	if _, err := tx.Exec(ctx, `
		DELETE FROM simplefin_ignored_accounts
		WHERE workspace_id = $1 AND external_account_id = $2
	`, wsID, externalAccountID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO simplefin_account_links (
			workspace_id, budget_account_id, external_account_id, external_name,
			org_domain, org_name, currency, last_balance, last_synced_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		ON CONFLICT (workspace_id, external_account_id) DO UPDATE SET
			budget_account_id = EXCLUDED.budget_account_id,
			external_name = COALESCE(NULLIF(EXCLUDED.external_name, ''), simplefin_account_links.external_name),
			org_domain = COALESCE(NULLIF(EXCLUDED.org_domain, ''), simplefin_account_links.org_domain),
			org_name = COALESCE(NULLIF(EXCLUDED.org_name, ''), simplefin_account_links.org_name),
			currency = COALESCE(NULLIF(EXCLUDED.currency, ''), simplefin_account_links.currency),
			last_balance = EXCLUDED.last_balance,
			last_synced_at = NOW(),
			updated_at = NOW()
	`, wsID, budgetAccountID, externalAccountID, strings.TrimSpace(externalName),
		strings.TrimSpace(orgDomain), strings.TrimSpace(orgName), currency, balance.Round(2),
	); err != nil {
		return err
	}
	return nil
}

func collectRollupWallets(ru LinkRollupMapping) []LinkRollupWallet {
	seen := make(map[string]struct{})
	out := make([]LinkRollupWallet, 0, len(ru.Wallets)+len(ru.ExternalAccountIDs))
	for _, w := range ru.Wallets {
		id := strings.TrimSpace(w.ExternalAccountID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		w.ExternalAccountID = id
		out = append(out, w)
	}
	for _, id := range ru.ExternalAccountIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, LinkRollupWallet{ExternalAccountID: id})
	}
	return out
}
