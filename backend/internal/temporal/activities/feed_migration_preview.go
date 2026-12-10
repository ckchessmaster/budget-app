package activities

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/plaid"
	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"go.temporal.io/sdk/temporal"
)

const (
	maxPreviewPlaidPages     = 10
	maxPreviewSampleItems    = 60
	maxSimpleFINPreviewDays  = 90
	defaultSimpleFINLookback = 30
)

// FeedMigrationActivities hosts read-only activities for previewing a SimpleFIN <-> Plaid
// account migration before committing any link changes or cursor updates.
type FeedMigrationActivities struct {
	Pool            *pgxpool.Pool
	Vault           crypto.Vault
	SimpleFINClient simplefin.Client
	PlaidClient     plaid.Client
	MockBaseURL     string
	Now             func() time.Time
}

func (a *FeedMigrationActivities) currentTime() time.Time {
	if a != nil && a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// FeedMigrationAccountMapping describes one target-provider account and the existing
// budget account (or nil for a new account) the user plans to map it onto.
type FeedMigrationAccountMapping struct {
	SourceAccountID string     `json:"source_account_id"`
	BudgetAccountID *uuid.UUID `json:"budget_account_id,omitempty"`
	AccountName     string     `json:"account_name,omitempty"`
	AccountType     string     `json:"account_type,omitempty"`
}

// FeedMigrationPreviewActivityInput carries scope, target provider, and mappings.
// Credentials are never placed in workflow or activity inputs.
type FeedMigrationPreviewActivityInput struct {
	temporalinternal.SyncScope
	TargetProvider  string                        `json:"target_provider"` // "plaid" | "simplefin"
	PlaidItemID     *uuid.UUID                    `json:"plaid_item_id,omitempty"`
	CutoverOverride *time.Time                    `json:"cutover_override,omitempty"`
	Mappings        []FeedMigrationAccountMapping `json:"mappings"`
}

type PreviewTxItem struct {
	Action          string `json:"action"` // "adopt_posted" | "settle_pending" | "insert_new" | "skip_closed_month"
	TransactionDate string `json:"transaction_date"`
	Merchant        string `json:"merchant"`
	Amount          string `json:"amount"`
	Status          string `json:"status"` // "POSTED" | "PENDING"
	MatchedMerchant string `json:"matched_merchant,omitempty"`
	MatchedDate     string `json:"matched_date,omitempty"`
	MatchedTxID     string `json:"matched_tx_id,omitempty"`
	PreservesWork   bool   `json:"preserves_work,omitempty"`
}

type PreviewUnmatchedPendingItem struct {
	ID              string `json:"id"`
	TransactionDate string `json:"transaction_date"`
	Merchant        string `json:"merchant"`
	Amount          string `json:"amount"`
	Provider        string `json:"provider"`
	PendingDropped  bool   `json:"pending_dropped"`
}

type FeedMigrationAccountPreview struct {
	SourceAccountID         string                        `json:"source_account_id"`
	SourceName              string                        `json:"source_name"`
	BudgetAccountID         *uuid.UUID                    `json:"budget_account_id,omitempty"`
	BudgetAccountName       string                        `json:"budget_account_name,omitempty"`
	CurrentProvider         string                        `json:"current_provider"` // "simplefin" | "plaid" | "manual" | "new"
	AppBalance              *string                       `json:"app_balance,omitempty"`
	ProviderBalance         *string                       `json:"provider_balance,omitempty"`
	BalanceDelta            *string                       `json:"balance_delta,omitempty"`
	BalanceDiffers          bool                          `json:"balance_differs"`
	LatestPostedDate        *string                       `json:"latest_posted_date,omitempty"`
	EffectiveCutoverDate    *string                       `json:"effective_cutover_date,omitempty"`
	SkippedHistoricalCount  int                           `json:"skipped_historical_count"`
	AdoptedInPlaceCount     int                           `json:"adopted_in_place_count"`
	SettledPendingCount     int                           `json:"settled_pending_count"`
	NewInsertCount          int                           `json:"new_insert_count"`
	SkippedClosedMonthCount int                           `json:"skipped_closed_month_count"`
	FetchedTxCount          int                           `json:"fetched_tx_count"`
	UnmatchedOldPending     []PreviewUnmatchedPendingItem `json:"unmatched_old_pending"`
	Samples                 []PreviewTxItem               `json:"samples"`
	Warnings                []string                      `json:"warnings,omitempty"`
}

type FeedMigrationPreviewResult struct {
	TargetProvider string                        `json:"target_provider"`
	PlaidItemID    *uuid.UUID                    `json:"plaid_item_id,omitempty"`
	PreviewedAt    time.Time                     `json:"previewed_at"`
	Accounts       []FeedMigrationAccountPreview `json:"accounts"`
	Warnings       []string                      `json:"warnings,omitempty"`
}

type previewIncomingTx struct {
	record               TxRecord
	pendingTransactionID *string
}

type previewProviderSource struct {
	sourceName string
	balance    *decimal.Decimal
	txs        []previewIncomingTx
}

// PreviewFeedMigrationActivity fetches live data from the target provider (SimpleFIN or
// Plaid) without persisting any cursors, sync timestamps, or transaction rows, and
// computes the exact migration outcome per mapped account.
func (a *FeedMigrationActivities) PreviewFeedMigrationActivity(
	ctx context.Context,
	input FeedMigrationPreviewActivityInput,
) (*FeedMigrationPreviewResult, error) {
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"workspace_id and user_id are required for migration preview",
			"InvalidMigrationPreviewScope", nil)
	}
	target := strings.ToLower(strings.TrimSpace(input.TargetProvider))
	if target != "plaid" && target != "simplefin" {
		return nil, temporal.NewNonRetryableApplicationError(
			"target_provider must be plaid or simplefin",
			"InvalidTargetProvider", nil)
	}
	if len(input.Mappings) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"at least one account mapping is required",
			"EmptyMigrationMappings", nil)
	}

	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)
	now := a.currentTime().UTC()
	normalizer := merchant.NewStandardNormalizer()

	var (
		sourcesByID  map[string]*previewProviderSource
		feedWarnings []string
		err          error
	)
	if target == "plaid" {
		sourcesByID, feedWarnings, err = a.fetchPlaidPreviewSources(ctx, input, now, normalizer)
	} else {
		sourcesByID, feedWarnings, err = a.fetchSimpleFINPreviewSources(ctx, input, now, normalizer)
	}
	if err != nil {
		return nil, err
	}

	res := &FeedMigrationPreviewResult{
		TargetProvider: target,
		PlaidItemID:    input.PlaidItemID,
		PreviewedAt:    now,
		Accounts:       make([]FeedMigrationAccountPreview, 0, len(input.Mappings)),
		Warnings:       feedWarnings,
	}

	err = db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		closedMonths, err := loadClosedMonths(ctx, tx, input.WorkspaceID)
		if err != nil {
			return err
		}
		tombstones, err := loadPendingTombstones(ctx, tx, input.WorkspaceID)
		if err != nil {
			return err
		}
		existingExtIDs, err := loadExistingExternalIDs(ctx, tx, input.WorkspaceID)
		if err != nil {
			return err
		}

		for _, m := range input.Mappings {
			srcID := strings.TrimSpace(m.SourceAccountID)
			src := sourcesByID[srcID]
			preview, err := simulateAccountMigration(
				ctx, tx, input.WorkspaceID, target, m, src,
				input.CutoverOverride, closedMonths, tombstones, existingExtIDs, normalizer,
			)
			if err != nil {
				return err
			}
			res.Accounts = append(res.Accounts, preview)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return res, nil
}

func (a *FeedMigrationActivities) fetchPlaidPreviewSources(
	ctx context.Context,
	input FeedMigrationPreviewActivityInput,
	now time.Time,
	normalizer merchant.Normalizer,
) (map[string]*previewProviderSource, []string, error) {
	if input.PlaidItemID == nil || *input.PlaidItemID == uuid.Nil {
		return nil, nil, temporal.NewNonRetryableApplicationError(
			"plaid_item_id is required when target_provider is plaid",
			"MissingPlaidItemID", nil)
	}
	if a.PlaidClient == nil {
		return nil, nil, temporal.NewNonRetryableApplicationError(
			"plaid client is not configured",
			"PlaidNotConfigured", nil)
	}

	var encToken string
	var status string
	fallbackAccts := make(map[string]plaid.PlaidAccountDTO)

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT access_token_encrypted, status
			FROM plaid_items
			WHERE id = $1 AND workspace_id = $2
		`, *input.PlaidItemID, input.WorkspaceID).Scan(&encToken, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return temporal.NewNonRetryableApplicationError("plaid item not found", "PlaidItemNotFound", nil)
		}
		if err != nil {
			return err
		}
		if status == "removed" || strings.TrimSpace(encToken) == "" {
			return temporal.NewNonRetryableApplicationError("plaid item is removed or missing credentials", "PlaidItemUnavailable", nil)
		}

		rows, err := tx.Query(ctx, `
			SELECT plaid_account_id, name, account_type, account_subtype, current_balance
			FROM plaid_accounts
			WHERE plaid_item_id = $1 AND workspace_id = $2
		`, *input.PlaidItemID, input.WorkspaceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var paID, name, aType, aSub string
			var curBal *decimal.Decimal
			if err := rows.Scan(&paID, &name, &aType, &aSub, &curBal); err != nil {
				return err
			}
			var balPtr *float64
			if curBal != nil {
				f, _ := curBal.Float64()
				balPtr = &f
			}
			fallbackAccts[paID] = plaid.PlaidAccountDTO{
				AccountID: paID,
				Name:      name,
				Type:      aType,
				Subtype:   aSub,
				Balances:  plaid.PlaidBalances{Current: balPtr},
			}
		}
		return rows.Err()
	}); err != nil {
		return nil, nil, err
	}

	accessToken, err := a.Vault.Decrypt(encToken)
	if err != nil {
		return nil, nil, temporal.NewNonRetryableApplicationError(
			"failed to decrypt plaid access token",
			"PlaidDecryptError", err)
	}

	acctTypesBySource := make(map[string]account.AccountType, len(input.Mappings))
	for _, m := range input.Mappings {
		if t := strings.TrimSpace(m.AccountType); t != "" {
			acctTypesBySource[strings.TrimSpace(m.SourceAccountID)] = account.AccountType(t)
		}
	}

	sources := make(map[string]*previewProviderSource)
	var warnings []string

	// Fetch initial sync pages in memory without persisting sync_cursor.
	cursor := ""
	liveAccounts := make(map[string]plaid.PlaidAccountDTO)
	for page := 0; page < maxPreviewPlaidPages; page++ {
		resp, syncErr := a.PlaidClient.TransactionsSync(ctx, accessToken, cursor)
		if syncErr != nil {
			var apiErr *plaid.APIError
			if errors.As(syncErr, &apiErr) {
				if apiErr.IsItemLoginRequired() || apiErr.IsItemNotFound() {
					return nil, nil, temporal.NewNonRetryableApplicationError(apiErr.Error(), apiErr.ErrorCode, syncErr)
				}
			}
			return nil, nil, syncErr
		}
		for _, pa := range resp.Accounts {
			liveAccounts[pa.AccountID] = pa
		}
		for _, dto := range resp.Added {
			src := ensurePreviewSource(sources, dto.AccountID)
			src.txs = append(src.txs, plaidDTOToPreviewIncoming(dto, now, normalizer))
		}
		if !resp.HasMore || resp.NextCursor == "" || resp.NextCursor == cursor {
			break
		}
		cursor = resp.NextCursor
		if page == maxPreviewPlaidPages-1 {
			warnings = append(warnings, "Plaid returned more than 10 pages of history; preview covers the first 10 pages.")
		}
	}

	if len(liveAccounts) == 0 {
		if acctsResp, acctErr := a.PlaidClient.GetAccounts(ctx, accessToken); acctErr == nil && acctsResp != nil {
			for _, pa := range acctsResp.Accounts {
				liveAccounts[pa.AccountID] = pa
			}
		}
	}

	for id, pa := range fallbackAccts {
		if _, ok := liveAccounts[id]; !ok {
			liveAccounts[id] = pa
		}
	}
	for id, pa := range liveAccounts {
		src := ensurePreviewSource(sources, id)
		src.sourceName = pa.Name
		if pa.Balances.Current != nil {
			acctType, hasMappedType := acctTypesBySource[id]
			if !hasMappedType {
				acctType = plaid.MapPlaidAccountType(pa.Type, pa.Subtype)
			}
			bal := plaid.LedgerBalanceFromPlaid(acctType, *pa.Balances.Current)
			src.balance = &bal
		}
	}

	return sources, warnings, nil
}

func (a *FeedMigrationActivities) fetchSimpleFINPreviewSources(
	ctx context.Context,
	input FeedMigrationPreviewActivityInput,
	now time.Time,
	normalizer merchant.Normalizer,
) (map[string]*previewProviderSource, []string, error) {
	if a.SimpleFINClient == nil {
		return nil, nil, temporal.NewNonRetryableApplicationError(
			"simplefin client is not configured",
			"SimpleFINNotConfigured", nil)
	}

	var encryptedAccessURL string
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
		return err
	}); err != nil {
		return nil, nil, err
	}
	if encryptedAccessURL == "" {
		return nil, nil, temporal.NewNonRetryableApplicationError(
			"stored SimpleFIN connection has no access URL",
			"SimpleFINConnectionIncomplete", nil)
	}

	accessURL, err := a.Vault.Decrypt(encryptedAccessURL)
	if err != nil {
		return nil, nil, temporal.NewNonRetryableApplicationError(
			"failed to decrypt SimpleFIN access URL",
			"SimpleFINDecryptError", err)
	}
	accessURL = rebaseMockBridgeURL(accessURL, a.MockBaseURL)

	since := now.AddDate(0, 0, -defaultSimpleFINLookback)
	if input.CutoverOverride != nil {
		// Include 7 days before an explicit cutover override (capped at 90 days) so the
		// preview can demonstrate historical skipping as well as overlap adoption.
		candidateSince := input.CutoverOverride.UTC().AddDate(0, 0, -7)
		minSince := now.AddDate(0, 0, -maxSimpleFINPreviewDays)
		if candidateSince.Before(minSince) {
			candidateSince = minSince
		}
		if candidateSince.Before(since) {
			since = candidateSince
		}
	}

	data, err := a.SimpleFINClient.FetchData(ctx, accessURL, since)
	if err != nil {
		var authErr *simplefin.AuthError
		if errors.As(err, &authErr) || errors.Is(err, simplefin.ErrInvalidAccessURL) {
			return nil, nil, temporal.NewNonRetryableApplicationError(err.Error(), "SimpleFINAuthError", err)
		}
		return nil, nil, err
	}

	sources := make(map[string]*previewProviderSource)
	for _, acct := range data.Accounts {
		src := ensurePreviewSource(sources, acct.ID)
		src.sourceName = acct.Name
		if parsed, parseErr := decimal.NewFromString(acct.Balance); parseErr == nil {
			b := parsed.Round(2)
			src.balance = &b
		}
		for _, dto := range acct.Transactions {
			if item, ok := simplefinDTOToPreviewIncoming(dto, normalizer); ok {
				src.txs = append(src.txs, item)
			}
		}
	}
	for _, dto := range data.Transactions {
		if item, ok := simplefinDTOToPreviewIncoming(dto, normalizer); ok {
			src := ensurePreviewSource(sources, dto.AccountID)
			src.txs = append(src.txs, item)
		}
	}

	return sources, data.Errors, nil
}

func ensurePreviewSource(m map[string]*previewProviderSource, id string) *previewProviderSource {
	if s, ok := m[id]; ok {
		return s
	}
	s := &previewProviderSource{}
	m[id] = s
	return s
}

func plaidDTOToPreviewIncoming(
	dto plaid.PlaidTransactionDTO,
	now time.Time,
	normalizer merchant.Normalizer,
) previewIncomingTx {
	status := "POSTED"
	if dto.Pending {
		status = "PENDING"
	}
	mRaw := plaidMerchantRaw(dto)
	return previewIncomingTx{
		record: TxRecord{
			ExternalID:      plaidExternalTxID(dto.TransactionID),
			Amount:          plaid.LedgerAmountFromPlaid(dto.Amount),
			MerchantRaw:     mRaw,
			MerchantClean:   normalizer.Clean(mRaw),
			TransactionDate: parsePlaidDate(dto.Date, dto.AuthorizedDate, now),
			Status:          status,
		},
		pendingTransactionID: dto.PendingTransactionID,
	}
}

func simplefinDTOToPreviewIncoming(
	dto simplefin.TransactionDTO,
	normalizer merchant.Normalizer,
) (previewIncomingTx, bool) {
	amt, err := decimal.NewFromString(dto.Amount)
	if err != nil {
		return previewIncomingTx{}, false
	}
	status := "POSTED"
	if dto.Pending {
		status = "PENDING"
	}
	return previewIncomingTx{
		record: TxRecord{
			ExternalID:      dto.ID,
			Amount:          amt.Round(2),
			MerchantRaw:     dto.Description,
			MerchantClean:   normalizer.Clean(dto.Description),
			TransactionDate: transactionDate(dto),
			Status:          status,
		},
	}, true
}

func loadExistingExternalIDs(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT external_transaction_id
		FROM transactions
		WHERE workspace_id = $1 AND external_transaction_id IS NOT NULL
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var extID string
		if err := rows.Scan(&extID); err != nil {
			return nil, err
		}
		out[extID] = true
	}
	return out, rows.Err()
}

func loadReceiptLinkedTxIDs(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	pool []TxRecord,
) (map[uuid.UUID]bool, error) {
	if len(pool) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, 0, len(pool))
	for _, r := range pool {
		ids = append(ids, r.ID)
	}
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT transaction_id
		FROM transaction_receipt_links
		WHERE workspace_id = $1 AND transaction_id = ANY($2)
	`, workspaceID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[uuid.UUID]bool)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func simulateAccountMigration(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	targetProvider string,
	mapping FeedMigrationAccountMapping,
	src *previewProviderSource,
	cutoverOverride *time.Time,
	closedMonths map[string]bool,
	tombstones map[string]bool,
	existingExtIDs map[string]bool,
	normalizer merchant.Normalizer,
) (FeedMigrationAccountPreview, error) {
	preview := FeedMigrationAccountPreview{
		SourceAccountID:     strings.TrimSpace(mapping.SourceAccountID),
		SourceName:          strings.TrimSpace(mapping.AccountName),
		BudgetAccountID:     mapping.BudgetAccountID,
		UnmatchedOldPending: []PreviewUnmatchedPendingItem{},
		Samples:             []PreviewTxItem{},
	}
	if src != nil {
		if preview.SourceName == "" {
			preview.SourceName = src.sourceName
		}
		if src.balance != nil {
			s := src.balance.StringFixed(2)
			preview.ProviderBalance = &s
		}
		preview.FetchedTxCount = len(src.txs)
	}
	if preview.SourceName == "" {
		preview.SourceName = preview.SourceAccountID
	}

	// Case 1: New budget account (no existing history to deduplicate).
	if mapping.BudgetAccountID == nil || *mapping.BudgetAccountID == uuid.Nil {
		preview.CurrentProvider = "new"
		effectiveCutover := ComputeFeedCutoverDate(nil, cutoverOverride)
		if effectiveCutover != nil {
			s := effectiveCutover.Format("2006-01-02")
			preview.EffectiveCutoverDate = &s
		}
		if src != nil {
			var inserts []PreviewTxItem
			for _, item := range src.txs {
				rec := item.record
				if rec.Status == "POSTED" && ShouldSkipBeforeCutover(rec.TransactionDate, effectiveCutover) {
					preview.SkippedHistoricalCount++
					continue
				}
				if targetProvider == "plaid" && closedMonths[effectiveMonthKey(rec.TransactionDate, nil)] {
					preview.SkippedClosedMonthCount++
					continue
				}
				preview.NewInsertCount++
				inserts = append(inserts, PreviewTxItem{
					Action:          "insert_new",
					TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
					Merchant:        previewMerchantLabel(rec),
					Amount:          rec.Amount.StringFixed(2),
					Status:          rec.Status,
				})
			}
			preview.Samples = capPreviewSamples(nil, inserts)
		}
		return preview, nil
	}

	budgetID := *mapping.BudgetAccountID
	var (
		acctName     string
		acctType     string
		appBal       decimal.Decimal
		extAcctID    *string
		plaidAcctID  *string
		latestPosted *time.Time
	)
	err := tx.QueryRow(ctx, `
		SELECT a.name, a.type, a.current_balance, a.external_account_id,
		       (SELECT pa.plaid_account_id
		        FROM plaid_accounts pa
		        JOIN plaid_items pi ON pi.id = pa.plaid_item_id
		        WHERE pa.budget_account_id = a.id AND pa.workspace_id = a.workspace_id AND pi.status <> 'removed'
		        LIMIT 1) AS active_plaid_account_id,
		       (SELECT MAX(t.transaction_date)
		        FROM transactions t
		        WHERE t.workspace_id = a.workspace_id AND t.account_id = a.id
		          AND t.origin = 'BANK_FEED' AND t.status = 'POSTED') AS latest_posted_date
		FROM accounts a
		WHERE a.id = $1 AND a.workspace_id = $2
	`, budgetID, workspaceID).Scan(&acctName, &acctType, &appBal, &extAcctID, &plaidAcctID, &latestPosted)
	if errors.Is(err, pgx.ErrNoRows) {
		return preview, temporal.NewNonRetryableApplicationError(
			"mapped budget account not found",
			"BudgetAccountNotFound", nil)
	}
	if err != nil {
		return preview, err
	}

	preview.BudgetAccountName = acctName
	appBalStr := appBal.Round(2).StringFixed(2)
	preview.AppBalance = &appBalStr

	switch {
	case plaidAcctID != nil && *plaidAcctID != "":
		preview.CurrentProvider = "plaid"
	case extAcctID != nil && *extAcctID != "":
		preview.CurrentProvider = "simplefin"
	default:
		preview.CurrentProvider = "manual"
	}

	if preview.CurrentProvider == targetProvider {
		preview.Warnings = append(preview.Warnings,
			"This budget account is already linked to "+targetProvider+"; cross-provider adoption only merges rows from the other provider.")
	} else if preview.CurrentProvider != "manual" {
		preview.Warnings = append(preview.Warnings,
			"Committing will replace the existing "+preview.CurrentProvider+" feed link on this account.")
	}

	if src != nil && src.balance != nil {
		delta := src.balance.Sub(appBal).Round(2)
		deltaStr := delta.StringFixed(2)
		preview.BalanceDelta = &deltaStr
		preview.BalanceDiffers = !delta.IsZero()
	}

	if latestPosted != nil {
		s := latestPosted.UTC().Format("2006-01-02")
		preview.LatestPostedDate = &s
	}
	effectiveCutover := ComputeFeedCutoverDate(latestPosted, cutoverOverride)
	if effectiveCutover != nil {
		s := effectiveCutover.Format("2006-01-02")
		preview.EffectiveCutoverDate = &s
	}

	if src == nil || len(src.txs) == 0 {
		// Still report any unmatched pending rows on the account.
		pendingPool, err := loadAccountPendingPool(ctx, tx, workspaceID, budgetID)
		if err != nil {
			return preview, err
		}
		preview.UnmatchedOldPending = toUnmatchedPendingItems(pendingPool)
		return preview, nil
	}

	manualPool, err := loadAccountManualPool(ctx, tx, workspaceID, budgetID)
	if err != nil {
		return preview, err
	}
	pendingPool, err := loadAccountPendingPool(ctx, tx, workspaceID, budgetID)
	if err != nil {
		return preview, err
	}

	// Build filtered incoming posted batch (excluding already-synced, tombstoned, and pre-cutover rows)
	// so cross-provider ambiguity detection matches the real sync activities.
	var nonSkippedPosted []TxRecord
	for _, item := range src.txs {
		rec := item.record
		rec.AccountID = budgetID
		if rec.Status != "POSTED" {
			continue
		}
		if existingExtIDs[rec.ExternalID] || tombstones[rec.ExternalID] {
			continue
		}
		if ShouldSkipBeforeCutover(rec.TransactionDate, effectiveCutover) {
			continue
		}
		nonSkippedPosted = append(nonSkippedPosted, rec)
	}

	crossPool, err := loadCrossProviderPostedPool(ctx, tx, workspaceID, nonSkippedPosted)
	if err != nil {
		return preview, err
	}
	receiptLinkedIDs, err := loadReceiptLinkedTxIDs(ctx, tx, workspaceID, crossPool)
	if err != nil {
		return preview, err
	}

	crossByID := make(map[uuid.UUID]TxRecord, len(crossPool))
	for _, r := range crossPool {
		crossByID[r.ID] = r
	}

	adoptedIDs := make(map[uuid.UUID]bool)
	usedPendingIDs := make(map[uuid.UUID]bool)
	var prioritySamples []PreviewTxItem
	var insertSamples []PreviewTxItem
	var incomingPendingRecords []TxRecord
	for _, item := range src.txs {
		if item.record.Status == "PENDING" {
			r := item.record
			r.AccountID = budgetID
			incomingPendingRecords = append(incomingPendingRecords, r)
		}
	}

	var unmatchedPosted []previewIncomingTx
	for _, item := range src.txs {
		rec := item.record
		rec.AccountID = budgetID
		if existingExtIDs[rec.ExternalID] {
			continue
		}
		if tombstones[rec.ExternalID] {
			continue
		}

		if rec.Status == "POSTED" {
			if ShouldSkipBeforeCutover(rec.TransactionDate, effectiveCutover) {
				preview.SkippedHistoricalCount++
				continue
			}

			// 1. Manual promotion
			if manualMatch := MatchIncomingBankToManual(rec, manualPool); manualMatch.Matched {
				manualPool = removePoolItem(manualPool, manualMatch.ManualTxID)
				continue
			}

			// 2. Direct pending_transaction_id link (Plaid)
			if item.pendingTransactionID != nil && strings.TrimSpace(*item.pendingTransactionID) != "" {
				pendingExtID := plaidExternalTxID(*item.pendingTransactionID)
				if pendingRec, ok := findInPoolByExtID(pendingPool, pendingExtID); ok {
					usedPendingIDs[pendingRec.ID] = true
					pendingPool = removePoolItem(pendingPool, pendingRec.ID)
					preview.SettledPendingCount++
					prioritySamples = append(prioritySamples, PreviewTxItem{
						Action:          "settle_pending",
						TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
						Merchant:        previewMerchantLabel(rec),
						Amount:          rec.Amount.StringFixed(2),
						Status:          "POSTED",
						MatchedMerchant: previewMerchantLabel(pendingRec),
						MatchedDate:     pendingRec.TransactionDate.UTC().Format("2006-01-02"),
						MatchedTxID:     pendingRec.ID.String(),
					})
					continue
				}
			}

			// 3. Cross-provider posted adoption
			if len(crossPool) > 0 {
				if match := MatchIncomingPostedCrossProvider(rec, crossPool, nonSkippedPosted, adoptedIDs); match.IsMatched {
					existingCross := crossByID[match.ExistingID]
					if closedMonths[effectiveMonthKey(existingCross.TransactionDate, existingCross.BudgetMonth)] {
						preview.SkippedClosedMonthCount++
						prioritySamples = append(prioritySamples, PreviewTxItem{
							Action:          "skip_closed_month",
							TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
							Merchant:        previewMerchantLabel(rec),
							Amount:          rec.Amount.StringFixed(2),
							Status:          "POSTED",
							MatchedMerchant: previewMerchantLabel(existingCross),
							MatchedDate:     existingCross.TransactionDate.UTC().Format("2006-01-02"),
							MatchedTxID:     existingCross.ID.String(),
						})
						continue
					}
					adoptedIDs[existingCross.ID] = true
					preview.AdoptedInPlaceCount++
					prioritySamples = append(prioritySamples, PreviewTxItem{
						Action:          "adopt_posted",
						TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
						Merchant:        previewMerchantLabel(rec),
						Amount:          rec.Amount.StringFixed(2),
						Status:          "POSTED",
						MatchedMerchant: previewMerchantLabel(existingCross),
						MatchedDate:     existingCross.TransactionDate.UTC().Format("2006-01-02"),
						MatchedTxID:     existingCross.ID.String(),
						PreservesWork:   txHasUserWork(existingCross, receiptLinkedIDs[existingCross.ID], normalizer),
					})
					continue
				}
			}

			// 4. Tier 1 pending->posted settlement (SimpleFIN) or exact pending match (Plaid)
			if targetProvider == "simplefin" {
				if pm := matchPostedTier1Exact(rec, pendingPool); pm.IsMatched {
					pendingRec := findInPoolByID(pendingPool, pm.ExistingID)
					usedPendingIDs[pm.ExistingID] = true
					pendingPool = removePoolItem(pendingPool, pm.ExistingID)
					preview.SettledPendingCount++
					prioritySamples = append(prioritySamples, PreviewTxItem{
						Action:          "settle_pending",
						TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
						Merchant:        previewMerchantLabel(rec),
						Amount:          rec.Amount.StringFixed(2),
						Status:          "POSTED",
						MatchedMerchant: previewMerchantLabel(pendingRec),
						MatchedDate:     pendingRec.TransactionDate.UTC().Format("2006-01-02"),
						MatchedTxID:     pendingRec.ID.String(),
					})
					continue
				}
				itemCopy := item
				itemCopy.record = rec
				unmatchedPosted = append(unmatchedPosted, itemCopy)
				continue
			}

			if pm := MatchPostedToPendingExact(rec, pendingPool, nil); pm.IsMatched {
				pendingRec := findInPoolByID(pendingPool, pm.ExistingID)
				usedPendingIDs[pm.ExistingID] = true
				pendingPool = removePoolItem(pendingPool, pm.ExistingID)
				preview.SettledPendingCount++
				prioritySamples = append(prioritySamples, PreviewTxItem{
					Action:          "settle_pending",
					TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
					Merchant:        previewMerchantLabel(rec),
					Amount:          rec.Amount.StringFixed(2),
					Status:          "POSTED",
					MatchedMerchant: previewMerchantLabel(pendingRec),
					MatchedDate:     pendingRec.TransactionDate.UTC().Format("2006-01-02"),
					MatchedTxID:     pendingRec.ID.String(),
				})
				continue
			}

			if closedMonths[effectiveMonthKey(rec.TransactionDate, nil)] {
				preview.SkippedClosedMonthCount++
				prioritySamples = append(prioritySamples, PreviewTxItem{
					Action:          "skip_closed_month",
					TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
					Merchant:        previewMerchantLabel(rec),
					Amount:          rec.Amount.StringFixed(2),
					Status:          "POSTED",
				})
				continue
			}
			preview.NewInsertCount++
			insertSamples = append(insertSamples, PreviewTxItem{
				Action:          "insert_new",
				TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
				Merchant:        previewMerchantLabel(rec),
				Amount:          rec.Amount.StringFixed(2),
				Status:          "POSTED",
			})
			continue
		}

		// PENDING row
		if manualMatch := MatchIncomingBankToManual(rec, manualPool); manualMatch.Matched {
			manualPool = removePoolItem(manualPool, manualMatch.ManualTxID)
			continue
		}
		if len(pendingPool) > 0 {
			if match := MatchPendingToPending(rec, pendingPool, incomingPendingRecords); match.IsMatched {
				usedPendingIDs[match.ExistingID] = true
				pendingPool = removePoolItem(pendingPool, match.ExistingID)
				continue
			}
		}
		preview.NewInsertCount++
		insertSamples = append(insertSamples, PreviewTxItem{
			Action:          "insert_new",
			TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
			Merchant:        previewMerchantLabel(rec),
			Amount:          rec.Amount.StringFixed(2),
			Status:          "PENDING",
		})
	}

	// SimpleFIN Tier 4 fallback pass for remaining posted rows.
	if targetProvider == "simplefin" && len(unmatchedPosted) > 0 {
		batchRecs := make([]TxRecord, len(unmatchedPosted))
		for i, it := range unmatchedPosted {
			batchRecs[i] = it.record
		}
		for _, it := range unmatchedPosted {
			rec := it.record
			if pm := MatchPostedToPendingExact(rec, pendingPool, batchRecs); pm.IsMatched {
				pendingRec := findInPoolByID(pendingPool, pm.ExistingID)
				usedPendingIDs[pm.ExistingID] = true
				pendingPool = removePoolItem(pendingPool, pm.ExistingID)
				preview.SettledPendingCount++
				prioritySamples = append(prioritySamples, PreviewTxItem{
					Action:          "settle_pending",
					TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
					Merchant:        previewMerchantLabel(rec),
					Amount:          rec.Amount.StringFixed(2),
					Status:          "POSTED",
					MatchedMerchant: previewMerchantLabel(pendingRec),
					MatchedDate:     pendingRec.TransactionDate.UTC().Format("2006-01-02"),
					MatchedTxID:     pendingRec.ID.String(),
				})
				continue
			}
			preview.NewInsertCount++
			insertSamples = append(insertSamples, PreviewTxItem{
				Action:          "insert_new",
				TransactionDate: rec.TransactionDate.UTC().Format("2006-01-02"),
				Merchant:        previewMerchantLabel(rec),
				Amount:          rec.Amount.StringFixed(2),
				Status:          "POSTED",
			})
		}
	}

	preview.UnmatchedOldPending = toUnmatchedPendingItems(pendingPool)
	preview.Samples = capPreviewSamples(prioritySamples, insertSamples)
	return preview, nil
}

func loadAccountManualPool(ctx context.Context, tx pgx.Tx, workspaceID, accountID uuid.UUID) ([]TxRecord, error) {
	all, err := loadTxPool(ctx, tx, workspaceID, "origin = 'MANUAL_OFFLINE'")
	if err != nil {
		return nil, err
	}
	return filterTxPoolByAccount(all, accountID), nil
}

func loadAccountPendingPool(ctx context.Context, tx pgx.Tx, workspaceID, accountID uuid.UUID) ([]TxRecord, error) {
	all, err := loadTxPool(ctx, tx, workspaceID, "status = 'PENDING' AND origin = 'BANK_FEED'")
	if err != nil {
		return nil, err
	}
	return filterTxPoolByAccount(all, accountID), nil
}

func filterTxPoolByAccount(pool []TxRecord, accountID uuid.UUID) []TxRecord {
	var out []TxRecord
	for _, r := range pool {
		if r.AccountID == accountID {
			out = append(out, r)
		}
	}
	return out
}

func findInPoolByExtID(pool []TxRecord, extID string) (TxRecord, bool) {
	for _, r := range pool {
		if r.ExternalID == extID {
			return r, true
		}
	}
	return TxRecord{}, false
}

func findInPoolByID(pool []TxRecord, id uuid.UUID) TxRecord {
	for _, r := range pool {
		if r.ID == id {
			return r
		}
	}
	return TxRecord{}
}

func previewMerchantLabel(rec TxRecord) string {
	if s := strings.TrimSpace(rec.MerchantClean); s != "" {
		return s
	}
	return strings.TrimSpace(rec.MerchantRaw)
}

func txHasUserWork(rec TxRecord, hasReceipt bool, normalizer merchant.Normalizer) bool {
	if rec.HasSplits || hasReceipt || rec.CategoryID != nil || rec.PlannedIncomeID != nil || rec.BudgetMonth != nil {
		return true
	}
	if rec.UserNotes != nil && strings.TrimSpace(*rec.UserNotes) != "" {
		return true
	}
	return strings.TrimSpace(rec.MerchantClean) != "" && rec.MerchantClean != normalizer.Clean(rec.MerchantRaw)
}

func toUnmatchedPendingItems(pool []TxRecord) []PreviewUnmatchedPendingItem {
	out := make([]PreviewUnmatchedPendingItem, 0, len(pool))
	for _, p := range pool {
		provider := txProviderOfExternalID(p.ExternalID)
		if provider == "" {
			provider = "unknown"
		}
		out = append(out, PreviewUnmatchedPendingItem{
			ID:              p.ID.String(),
			TransactionDate: p.TransactionDate.UTC().Format("2006-01-02"),
			Merchant:        previewMerchantLabel(p),
			Amount:          p.Amount.StringFixed(2),
			Provider:        provider,
			PendingDropped:  p.PendingDropped,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].TransactionDate > out[j].TransactionDate
	})
	return out
}

func capPreviewSamples(priority, inserts []PreviewTxItem) []PreviewTxItem {
	out := make([]PreviewTxItem, 0, maxPreviewSampleItems)
	sort.SliceStable(priority, func(i, j int) bool {
		return priority[i].TransactionDate > priority[j].TransactionDate
	})
	sort.SliceStable(inserts, func(i, j int) bool {
		return inserts[i].TransactionDate > inserts[j].TransactionDate
	})
	for _, it := range priority {
		if len(out) >= maxPreviewSampleItems {
			return out
		}
		out = append(out, it)
	}
	for _, it := range inserts {
		if len(out) >= maxPreviewSampleItems {
			return out
		}
		out = append(out, it)
	}
	return out
}
