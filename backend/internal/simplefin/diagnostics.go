package simplefin

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Diagnostics answers "is my bank feed actually delivering data?" with facts pulled
// only from the database. The sync-job columns (last_synced_at, last_sync_status,
// last_sync_error) say the workflow ran; the transaction dates say whether the bank
// sent anything new. A bridge that keeps answering 200 with a frozen snapshot looks
// healthy everywhere except here, which is exactly the failure this endpoint exists
// to surface.
//
// Like the rest of this package, it never dials a bank: a live probe would put the
// access URL — a bearer credential — into a request path and hold a pooled connection
// open for as long as the bridge takes.

const diagnosticsStaleDays = 30

type SimpleFINDiagnosticsResponse struct {
	Connected        bool                          `json:"connected"`
	PendingClaim     bool                          `json:"pending_claim"`
	IsDemoBridge     bool                          `json:"is_demo_bridge"`
	LastSyncedAt     *time.Time                    `json:"last_synced_at"`
	LastSyncStatus   string                        `json:"last_sync_status"`
	LastSyncError    *string                       `json:"last_sync_error,omitempty"`
	LastSyncWarnings []string                      `json:"last_sync_warnings"`
	Feed             SimpleFINDiagnosticsFeed      `json:"feed"`
	Accounts         []SimpleFINDiagnosticsAccount `json:"accounts"`
}

type SimpleFINDiagnosticsFeed struct {
	LinkedAccounts          int        `json:"linked_accounts"`
	NewestTransactionDate   *time.Time `json:"newest_transaction_date"`
	TransactionsLast7Days   int        `json:"transactions_last_7_days"`
	PendingTransactions     int        `json:"pending_transactions"`
	NoNewTransactions30Days bool       `json:"no_new_transactions_in_30_days"`
}

type SimpleFINDiagnosticsAccount struct {
	ID                     uuid.UUID       `json:"id"`
	Name                   string          `json:"name"`
	ExternalAccountID      string          `json:"external_account_id"`
	CurrentBalance         decimal.Decimal `json:"current_balance"`
	LatestTransactionDate  *time.Time      `json:"latest_transaction_date"`
	TransactionsLast30Days int             `json:"transactions_last_30_days"`
}

// Diagnostics reports SimpleFIN connection health and feed freshness for the active
// workspace. Readable by every role: it is a status surface, not an administration one.
func (h *Handler) Diagnostics(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	resp := SimpleFINDiagnosticsResponse{
		LastSyncStatus:   "NOT_CONFIGURED",
		LastSyncWarnings: []string{},
		Accounts:         []SimpleFINDiagnosticsAccount{},
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, err := db.ActiveWorkspaceID(r.Context(), tx)
		if err != nil {
			return err
		}

		var accessURL string
		var warningsRaw []byte
		qErr := tx.QueryRow(r.Context(), `
			SELECT COALESCE(encrypted_access_url, ''),
			       pending_claim_token IS NOT NULL,
			       last_synced_at,
			       COALESCE(last_sync_status, 'OK'),
			       last_sync_error,
			       COALESCE(last_sync_warnings, '[]'::jsonb)
			FROM simplefin_connections
			WHERE workspace_id = $1
		`, wsID).Scan(&accessURL, &resp.PendingClaim, &resp.LastSyncedAt,
			&resp.LastSyncStatus, &resp.LastSyncError, &warningsRaw)
		if qErr != nil && !errors.Is(qErr, pgx.ErrNoRows) {
			return qErr
		}
		if qErr == nil {
			if accessURL != "" {
				resp.Connected = true
			}
			if len(warningsRaw) > 0 {
				var parsed []string
				if jsonErr := json.Unmarshal(warningsRaw, &parsed); jsonErr == nil && parsed != nil {
					resp.LastSyncWarnings = parsed
				}
			}
		}

		// The demo bridge is authoritative here, matching what /api/v1/settings reports:
		// a workspace with demo SimpleFIN state is fed by our own bridge, whatever the
		// stored access URL happens to say.
		var isDemo bool
		if bErr := tx.QueryRow(r.Context(), `
			SELECT EXISTS(SELECT 1 FROM demo_simplefin_state WHERE workspace_id = $1)
		`, wsID).Scan(&isDemo); bErr == nil {
			resp.IsDemoBridge = isDemo
		}

		rows, qErr := tx.Query(r.Context(), `
			SELECT a.id, a.name,
			       COALESCE(NULLIF(a.external_account_id, ''), MIN(sal.external_account_id), ''),
			       a.current_balance,
			       MAX(t.transaction_date) AS latest_transaction_date,
			       COUNT(t.id) FILTER (WHERE t.transaction_date >= CURRENT_DATE - ($2::int)) AS transactions_last_30_days
			FROM accounts a
			LEFT JOIN simplefin_account_links sal ON sal.budget_account_id = a.id AND sal.workspace_id = a.workspace_id
			LEFT JOIN transactions t ON t.account_id = a.id
			WHERE a.workspace_id = $1
			  AND (a.external_account_id IS NOT NULL OR sal.id IS NOT NULL OR a.simplefin_org_key IS NOT NULL)
			GROUP BY a.id, a.name, a.external_account_id, a.current_balance
			ORDER BY a.name
		`, wsID, diagnosticsStaleDays)
		if qErr != nil {
			return qErr
		}
		for rows.Next() {
			var acct SimpleFINDiagnosticsAccount
			if err := rows.Scan(&acct.ID, &acct.Name, &acct.ExternalAccountID,
				&acct.CurrentBalance, &acct.LatestTransactionDate, &acct.TransactionsLast30Days); err != nil {
				rows.Close()
				return err
			}
			resp.Accounts = append(resp.Accounts, acct)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		var newest *time.Time
		qErr = tx.QueryRow(r.Context(), `
			SELECT MAX(t.transaction_date),
			       COUNT(*) FILTER (WHERE t.transaction_date >= CURRENT_DATE - 7),
			       COUNT(*) FILTER (WHERE t.status = 'PENDING')
			FROM transactions t
			JOIN accounts a ON a.id = t.account_id
			WHERE a.workspace_id = $1
			  AND (
			      a.external_account_id IS NOT NULL
			      OR a.simplefin_org_key IS NOT NULL
			      OR EXISTS (
			          SELECT 1 FROM simplefin_account_links sal
			          WHERE sal.workspace_id = a.workspace_id AND sal.budget_account_id = a.id
			      )
			  )
		`, wsID).Scan(&newest, &resp.Feed.TransactionsLast7Days, &resp.Feed.PendingTransactions)
		if qErr != nil {
			return qErr
		}
		resp.Feed.LinkedAccounts = len(resp.Accounts)
		resp.Feed.NewestTransactionDate = newest
		// The top-level flag means "every linked account has been quiet for 30 days",
		// the shape of a wholly frozen feed. One active account must not mask a stale
		// one: per-account staleness lives in Accounts below.
		if len(resp.Accounts) > 0 {
			allQuiet := true
			for _, acct := range resp.Accounts {
				if acct.TransactionsLast30Days > 0 {
					allQuiet = false
					break
				}
			}
			resp.Feed.NoNewTransactions30Days = allQuiet
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_diagnostics")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

type ProbeDiagnosticsRequest struct {
	Mode         string `json:"mode,omitempty"`
	LookbackDays int    `json:"lookback_days,omitempty"`
}

// ProbeDiagnostics starts a read-only Temporal workflow that queries the workspace's
// SimpleFIN bridge directly and compares the live response against persisted accounts
// and transactions. Restricted to workspace owners because live probes count toward
// SimpleFIN's daily request quota.
func (h *Handler) ProbeDiagnostics(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.claim == nil {
		slog.Error("simplefin probe requested but no workflow starter is configured")
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	var req ProbeDiagnosticsRequest
	if r.Body != nil {
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil && !errors.Is(decErr, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid_request_body")
			return
		}
	}

	mode := ProbeMode(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = ProbeModeBalancesOnly
	}
	if mode != ProbeModeBalancesOnly && mode != ProbeModeFull {
		writeErr(w, http.StatusBadRequest, "invalid_probe_mode")
		return
	}

	lookbackDays := req.LookbackDays
	if mode == ProbeModeFull {
		if lookbackDays == 0 {
			lookbackDays = 30
		}
		if lookbackDays < 1 || lookbackDays > 90 {
			writeErr(w, http.StatusBadRequest, "invalid_lookback_days")
			return
		}
	} else {
		lookbackDays = 0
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

	workflowID, err := h.claim.Probe(r.Context(), temporalinternal.SyncScope{
		WorkspaceID: wsID,
		UserID:      userID,
	}, ProbeOptions{
		Mode:         mode,
		LookbackDays: lookbackDays,
	})
	if err != nil {
		slog.Error("failed to start simplefin probe workflow",
			"workspace_id", wsID, "error", err)
		writeErr(w, http.StatusBadGateway, "failed_to_start_probe")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": workflowID,
		"status":      "accepted",
	})
}
