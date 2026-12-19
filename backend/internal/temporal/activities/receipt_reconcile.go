package activities

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

type ReceiptActivities struct {
	Pool      *pgxpool.Pool
	Temporal  client.Client
	Extractor parser.DocumentExtractor
	// Vault decrypts the receipt_vision_settings API key in memory. It is never
	// placed in workflow inputs, results, or error strings.
	Vault                 crypto.Vault
	NotificationEvaluator notifications.Evaluator
}

type ReceiptActivityInput struct {
	temporalinternal.SyncScope
	ReceiptID uuid.UUID `json:"receipt_id"`
	// ForceReparse re-parses regardless of parse_method and refreshes parsed
	// fields. It defaults to false and is omitempty so in-flight
	// ReceiptReconcileWorkflow executions replay against the old payload.
	ForceReparse bool `json:"force_reparse,omitempty"`
}

type TryMatchReceiptResult struct {
	Matched             bool        `json:"matched"`
	Terminal            bool        `json:"terminal"`
	Status              string      `json:"status"`
	MatchedTransactions []uuid.UUID `json:"matched_transactions,omitempty"`
}

// ParseReceiptActivity parses receipt HTML/text or OCRs PDF/image attachments and
// persists extracted line items and category suggestions. Unparseable receipts record
// parse_error and still return nil so reconciliation can proceed to manual review.
// OCR runs outside any database transaction (ParseAndPersistReceiptPool uses short
// read/write transactions around it) so a slow tesseract run never holds a pooled
// connection or row locks.
func (a *ReceiptActivities) ParseReceiptActivity(ctx context.Context, input ReceiptActivityInput) error {
	ext := a.Extractor
	if ext == nil {
		ext = parser.NewCLIExtractor()
	}

	// Load the global vision config in a short RLS-scoped transaction, then run
	// the (potentially slow) HTTP/OCR work outside any transaction. Any config
	// or decryption problem degrades to local-OCR-only instead of failing the
	// receipt: vision is an optimization, never a hard dependency.
	var vision parser.VisionExtractor
	if a.Vault != nil {
		cfg, cfgErr := receipts.LoadVisionConfigForUser(ctx, a.Pool, input.UserID, input.WorkspaceID, a.Vault)
		if cfgErr != nil {
			slog.Warn("failed to load receipt vision settings; using local OCR only",
				"workspace_id", input.WorkspaceID, "receipt_id", input.ReceiptID, "error", cfgErr)
		} else if cfg != nil {
			vision = parser.NewOpenAIVisionExtractor(parser.VisionSettings{
				BaseURL: cfg.BaseURL,
				Model:   cfg.Model,
				APIKey:  cfg.APIKey,
				Timeout: time.Duration(cfg.TimeoutSeconds) * time.Second,
			})
		}
	}

	_, parseErr := receipts.ParseAndPersistReceiptPool(ctx, a.Pool, input.UserID, input.WorkspaceID, input.ReceiptID, ext, receipts.ParseOptions{
		ForceReparse:           input.ForceReparse,
		PreserveExistingFields: !input.ForceReparse,
		Vision:                 vision,
	})
	if parseErr != nil {
		if errors.Is(parseErr, receipts.ErrReceiptNotFound) ||
			errors.Is(parseErr, parser.ErrNoReceiptData) ||
			errors.Is(parseErr, parser.ErrOCRUnavailable) ||
			errors.Is(parseErr, parser.ErrEmptyExtraction) ||
			errors.Is(parseErr, parser.ErrUnsupportedContentType) {
			return nil
		}
		return parseErr
	}
	return nil
}

// TryMatchReceiptActivity attempts single or multi-package subset-sum matching of an
// UNMATCHED receipt against unlinked on-budget expense transactions within +/- 5 days.
func (a *ReceiptActivities) TryMatchReceiptActivity(ctx context.Context, input ReceiptActivityInput) (*TryMatchReceiptResult, error) {
	scopedCtx := db.WithWorkspaceID(ctx, input.WorkspaceID)
	var out TryMatchReceiptResult

	err := db.WithWorkspaceTx(scopedCtx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		matched, status, err := receipts.TryMatchReceiptTx(scopedCtx, tx, input.WorkspaceID, input.ReceiptID)
		if err != nil {
			return err
		}
		out.Status = status
		out.MatchedTransactions = matched
		if len(matched) > 0 {
			out.Matched = true
		} else if status != "UNMATCHED" {
			out.Terminal = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// MarkReceiptOrphanedActivity transitions an UNMATCHED receipt to ORPHANED after the
// 7-day reconciliation window expires and dispatches a Web Push alert.
func (a *ReceiptActivities) MarkReceiptOrphanedActivity(ctx context.Context, input ReceiptActivityInput) error {
	scopedCtx := db.WithWorkspaceID(ctx, input.WorkspaceID)
	var merchantName string
	var totalAmt *decimal.Decimal
	var transitioned bool

	err := db.WithWorkspaceTx(scopedCtx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		scanErr := tx.QueryRow(scopedCtx, `
			UPDATE receipts
			SET status = 'ORPHANED',
			    updated_at = NOW()
			WHERE id = $1 AND status = 'UNMATCHED'
			RETURNING merchant_name, total_amount
		`, input.ReceiptID).Scan(&merchantName, &totalAmt)
		if errors.Is(scanErr, pgx.ErrNoRows) {
			return nil
		}
		if scanErr != nil {
			return scanErr
		}
		transitioned = true
		return nil
	})
	if err != nil {
		return err
	}

	if transitioned && a.NotificationEvaluator != nil {
		if _, pushErr := a.NotificationEvaluator.NotifyReceiptOrphaned(
			scopedCtx, input.WorkspaceID, input.UserID, input.ReceiptID, merchantName, totalAmt,
		); pushErr != nil {
			slog.Warn("failed to send orphaned receipt web push alert",
				"workspace_id", input.WorkspaceID, "receipt_id", input.ReceiptID, "error", pushErr)
		}
	}
	return nil
}

// SignalPendingReceiptsActivity wakes active ReceiptReconcileWorkflow executions for
// any UNMATCHED receipts in the workspace after a SimpleFIN or Plaid sync completes.
func (a *ReceiptActivities) SignalPendingReceiptsActivity(ctx context.Context, scope temporalinternal.SyncScope) (int, error) {
	if a.Temporal == nil {
		return 0, nil
	}
	scopedCtx := db.WithWorkspaceID(ctx, scope.WorkspaceID)
	var receiptIDs []uuid.UUID
	err := db.WithWorkspaceTx(scopedCtx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		rows, qErr := tx.Query(scopedCtx, `
			SELECT id
			FROM receipts
			WHERE status = 'UNMATCHED'
			  AND created_at >= NOW() - INTERVAL '8 days'
			ORDER BY created_at DESC
			LIMIT 50
		`)
		if qErr != nil {
			return qErr
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if sErr := rows.Scan(&id); sErr != nil {
				return sErr
			}
			receiptIDs = append(receiptIDs, id)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}

	signaled := 0
	for _, rID := range receiptIDs {
		wfID := temporalinternal.ReceiptReconcileWorkflowID(scope.WorkspaceID, rID)
		sigErr := a.Temporal.SignalWorkflow(ctx, wfID, "", temporalinternal.SignalTransactionsSynced, nil)
		if sigErr == nil {
			signaled++
			continue
		}
		var notFound *serviceerror.NotFound
		if !errors.As(sigErr, &notFound) {
			slog.Warn("failed to signal receipt reconciliation workflow", "workflow_id", wfID, "error", sigErr)
		}
	}
	return signaled, nil
}
