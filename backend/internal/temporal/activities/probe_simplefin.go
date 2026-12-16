package activities

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"go.temporal.io/sdk/temporal"
)

const (
	defaultProbeLookbackDays = 30
	maxProbeLookbackDays     = 90
)

// SimpleFINProbeActivityInput carries the workspace scope and probe mode.
// Credentials are never placed in workflow or activity inputs.
type SimpleFINProbeActivityInput struct {
	temporalinternal.SyncScope
	Mode         simplefin.ProbeMode `json:"mode"`
	LookbackDays int                 `json:"lookback_days,omitempty"`
}

// SimpleFINProbeAccountComparison compares what the live SimpleFIN bridge just returned
// against what the app currently has persisted in PostgreSQL for the same external account.
type SimpleFINProbeAccountComparison struct {
	ExternalAccountID    string     `json:"external_account_id"`
	BridgeName           string     `json:"bridge_name,omitempty"`
	BridgeOrg            string     `json:"bridge_org,omitempty"`
	BridgeCurrency       string     `json:"bridge_currency,omitempty"`
	BridgeBalance        *string    `json:"bridge_balance,omitempty"`
	BridgeAvailable      *string    `json:"bridge_available_balance,omitempty"`
	BridgeBalanceDate    *time.Time `json:"bridge_balance_date,omitempty"`
	BridgeNewestTxDate   *time.Time `json:"bridge_newest_tx_date,omitempty"`
	BridgeTxCount        int        `json:"bridge_tx_count"`
	BridgePendingTxCount int        `json:"bridge_pending_tx_count"`

	Linked             bool       `json:"linked"`
	MissingFromBridge  bool       `json:"missing_from_bridge"`
	AppAccountID       *uuid.UUID `json:"app_account_id,omitempty"`
	AppName            string     `json:"app_name,omitempty"`
	AppBalance         *string    `json:"app_balance,omitempty"`
	AppNewestTxDate    *time.Time `json:"app_newest_tx_date,omitempty"`
	AppTxCountInWindow int        `json:"app_tx_count_in_window"`
	AppPendingTxCount  int        `json:"app_pending_tx_count"`
	BalanceDiffers     bool       `json:"balance_differs"`
	BridgeHasNewerTx   bool       `json:"bridge_has_newer_tx"`
}

// SimpleFINProbeResult is the durable, credential-free output of a live read-only probe.
type SimpleFINProbeResult struct {
	Mode              simplefin.ProbeMode               `json:"mode"`
	LookbackDays      int                               `json:"lookback_days,omitempty"`
	ProbedAt          time.Time                         `json:"probed_at"`
	IsDemoBridge      bool                              `json:"is_demo_bridge"`
	HTTPStatus        int                               `json:"http_status"`
	LatencyMS         int64                             `json:"latency_ms"`
	RequestURL        string                            `json:"request_url"`
	RetryAfterSeconds int                               `json:"retry_after_seconds,omitempty"`
	DecodeError       string                            `json:"decode_error,omitempty"`
	BridgeErrors      []string                          `json:"bridge_errors"`
	Accounts          []SimpleFINProbeAccountComparison `json:"accounts"`
	RawJSON           string                            `json:"raw_json"`
	RawJSONTruncated  bool                              `json:"raw_json_truncated"`
}

type dbAccountSnapshot struct {
	ID              uuid.UUID
	Name            string
	ExternalID      string
	CurrentBalance  decimal.Decimal
	NewestTxDate    *time.Time
	TxCountInWindow int
	PendingCount    int
}

// ProbeSimpleFINActivity executes a single read-only live request against the workspace's
// SimpleFIN bridge and compares the live payload against the workspace's persisted accounts
// and transactions. It never writes to the database.
func (a *BankActivities) ProbeSimpleFINActivity(ctx context.Context, input SimpleFINProbeActivityInput) (*SimpleFINProbeResult, error) {
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"workspace_id and user_id are required to probe SimpleFIN",
			"InvalidProbeScope", nil)
	}

	mode := input.Mode
	if mode == "" {
		mode = simplefin.ProbeModeBalancesOnly
	}
	if mode != simplefin.ProbeModeBalancesOnly && mode != simplefin.ProbeModeFull {
		return nil, temporal.NewNonRetryableApplicationError(
			"invalid probe mode", "InvalidProbeMode", nil)
	}

	lookbackDays := input.LookbackDays
	if mode == simplefin.ProbeModeFull {
		if lookbackDays <= 0 {
			lookbackDays = defaultProbeLookbackDays
		}
		if lookbackDays > maxProbeLookbackDays {
			lookbackDays = maxProbeLookbackDays
		}
	} else {
		lookbackDays = 0
	}

	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)
	var encryptedAccessURL string
	var isDemoBridge bool

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT COALESCE(encrypted_access_url, '')
			FROM simplefin_connections
			WHERE workspace_id = $1
		`, input.WorkspaceID).Scan(&encryptedAccessURL)
		if errors.Is(err, pgx.ErrNoRows) {
			return temporal.NewNonRetryableApplicationError(
				"no SimpleFIN connection is linked to this workspace",
				"SimpleFINConnectionMissing", nil)
		}
		if err != nil {
			return err
		}

		if demoErr := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM demo_simplefin_state WHERE workspace_id = $1)
		`, input.WorkspaceID).Scan(&isDemoBridge); demoErr != nil {
			return demoErr
		}
		return nil
	}); err != nil {
		return nil, err
	}

	if encryptedAccessURL == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"the stored SimpleFIN connection has no access URL",
			"SimpleFINConnectionIncomplete", nil)
	}

	accessURL, err := a.Vault.Decrypt(encryptedAccessURL)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"failed to open the stored SimpleFIN credentials",
			"SimpleFINDecryptError", err)
	}
	accessURL = rebaseMockBridgeURL(accessURL, a.MockBaseURL)

	now := a.currentTime().UTC()
	probeOpts := simplefin.ProbeOptions{
		Mode:         mode,
		LookbackDays: lookbackDays,
	}
	if mode == simplefin.ProbeModeFull {
		probeOpts.StartDate = now.AddDate(0, 0, -lookbackDays)
	}

	// Perform outbound HTTP call outside any database transaction.
	probeResp, err := a.Client.Probe(ctx, accessURL, probeOpts)
	if err != nil {
		if errors.Is(err, simplefin.ErrInvalidAccessURL) {
			return nil, temporal.NewNonRetryableApplicationError(err.Error(), "SimpleFINInvalidAccessURL", err)
		}
		return nil, err
	}

	// Read current DB state for linked accounts to build the side-by-side comparison.
	windowDays := lookbackDays
	if windowDays <= 0 {
		windowDays = defaultProbeLookbackDays
	}
	dbAccounts := make(map[string]dbAccountSnapshot)
	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		rows, qErr := tx.Query(ctx, `
			SELECT a.id, a.name, link.external_account_id, a.current_balance,
			       MAX(t.transaction_date) AS newest_tx_date,
			       COUNT(t.id) FILTER (WHERE t.transaction_date >= CURRENT_DATE - ($2::int)) AS tx_count_in_window,
			       COUNT(t.id) FILTER (WHERE t.status = 'PENDING') AS pending_count
			FROM (
				SELECT id, workspace_id, external_account_id
				FROM accounts
				WHERE workspace_id = $1 AND external_account_id IS NOT NULL
				UNION
				SELECT budget_account_id AS id, workspace_id, external_account_id
				FROM simplefin_account_links
				WHERE workspace_id = $1
			) link
			JOIN accounts a ON a.id = link.id AND a.workspace_id = link.workspace_id
			LEFT JOIN transactions t ON t.account_id = a.id
			GROUP BY a.id, a.name, link.external_account_id, a.current_balance
		`, input.WorkspaceID, windowDays)
		if qErr != nil {
			return qErr
		}
		defer rows.Close()

		for rows.Next() {
			var snap dbAccountSnapshot
			if scanErr := rows.Scan(
				&snap.ID, &snap.Name, &snap.ExternalID, &snap.CurrentBalance,
				&snap.NewestTxDate, &snap.TxCountInWindow, &snap.PendingCount,
			); scanErr != nil {
				return scanErr
			}
			dbAccounts[snap.ExternalID] = snap
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}

	result := &SimpleFINProbeResult{
		Mode:              mode,
		LookbackDays:      lookbackDays,
		ProbedAt:          now,
		IsDemoBridge:      isDemoBridge,
		HTTPStatus:        probeResp.HTTPStatus,
		LatencyMS:         probeResp.LatencyMS,
		RequestURL:        probeResp.RequestURL,
		RetryAfterSeconds: probeResp.RetryAfterSecs,
		DecodeError:       probeResp.DecodeError,
		BridgeErrors:      []string{},
		Accounts:          []SimpleFINProbeAccountComparison{},
		RawJSON:           probeResp.RawBody,
		RawJSONTruncated:  probeResp.RawBodyTruncated,
	}

	seenExternalIDs := make(map[string]struct{})
	if probeResp.Data != nil {
		if len(probeResp.Data.Errors) > 0 {
			result.BridgeErrors = append(result.BridgeErrors, probeResp.Data.Errors...)
		}
		for _, acct := range probeResp.Data.Accounts {
			seenExternalIDs[acct.ID] = struct{}{}
			cmp := SimpleFINProbeAccountComparison{
				ExternalAccountID: acct.ID,
				BridgeName:        acct.Name,
				BridgeCurrency:    acct.Currency,
			}
			if acct.Org != nil {
				if acct.Org.Name != "" {
					cmp.BridgeOrg = acct.Org.Name
				} else {
					cmp.BridgeOrg = acct.Org.Domain
				}
			}
			if acct.Balance != "" {
				bal := acct.Balance
				cmp.BridgeBalance = &bal
			}
			if acct.AvailableBalance != "" {
				avail := acct.AvailableBalance
				cmp.BridgeAvailable = &avail
			}
			if acct.BalanceDate > 0 {
				t := time.Unix(acct.BalanceDate, 0).UTC()
				cmp.BridgeBalanceDate = &t
			}

			var newestBridgeTx *time.Time
			for _, tx := range acct.Transactions {
				cmp.BridgeTxCount++
				if tx.Pending {
					cmp.BridgePendingTxCount++
				}
				ts := tx.Posted
				if ts == 0 {
					ts = tx.TransactedAt
				}
				if ts > 0 {
					txTime := time.Unix(ts, 0).UTC()
					if newestBridgeTx == nil || txTime.After(*newestBridgeTx) {
						tCopy := txTime
						newestBridgeTx = &tCopy
					}
				}
			}
			cmp.BridgeNewestTxDate = newestBridgeTx

			if snap, ok := dbAccounts[acct.ID]; ok {
				cmp.Linked = true
				idCopy := snap.ID
				cmp.AppAccountID = &idCopy
				cmp.AppName = snap.Name
				appBalStr := snap.CurrentBalance.StringFixed(2)
				cmp.AppBalance = &appBalStr
				cmp.AppNewestTxDate = snap.NewestTxDate
				cmp.AppTxCountInWindow = snap.TxCountInWindow
				cmp.AppPendingTxCount = snap.PendingCount

				if bridgeDec, parseErr := decimal.NewFromString(acct.Balance); parseErr == nil {
					cmp.BalanceDiffers = !bridgeDec.Round(2).Equal(snap.CurrentBalance.Round(2))
				}
				if newestBridgeTx != nil {
					if snap.NewestTxDate == nil {
						cmp.BridgeHasNewerTx = true
					} else {
						bridgeDay := newestBridgeTx.UTC().Format("2006-01-02")
						appDay := snap.NewestTxDate.UTC().Format("2006-01-02")
						cmp.BridgeHasNewerTx = bridgeDay > appDay
					}
				}
			}

			result.Accounts = append(result.Accounts, cmp)
		}
	}

	// Surface linked DB accounts that the bridge did not return (only when bridge returned 2xx decoded data).
	if probeResp.Data != nil {
		for extID, snap := range dbAccounts {
			if _, ok := seenExternalIDs[extID]; ok {
				continue
			}
			idCopy := snap.ID
			appBalStr := snap.CurrentBalance.StringFixed(2)
			result.Accounts = append(result.Accounts, SimpleFINProbeAccountComparison{
				ExternalAccountID:  extID,
				Linked:             true,
				MissingFromBridge:  true,
				AppAccountID:       &idCopy,
				AppName:            snap.Name,
				AppBalance:         &appBalStr,
				AppNewestTxDate:    snap.NewestTxDate,
				AppTxCountInWindow: snap.TxCountInWindow,
				AppPendingTxCount:  snap.PendingCount,
			})
		}
	}

	sort.Slice(result.Accounts, func(i, j int) bool {
		nameI := result.Accounts[i].AppName
		if nameI == "" {
			nameI = result.Accounts[i].BridgeName
		}
		nameJ := result.Accounts[j].AppName
		if nameJ == "" {
			nameJ = result.Accounts[j].BridgeName
		}
		if nameI != nameJ {
			return nameI < nameJ
		}
		return result.Accounts[i].ExternalAccountID < result.Accounts[j].ExternalAccountID
	})

	return result, nil
}
