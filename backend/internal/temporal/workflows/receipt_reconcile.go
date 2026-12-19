package workflows

import (
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const receiptReconcileWindow = 7 * 24 * time.Hour

type ReceiptReconcileInput struct {
	temporalinternal.SyncScope
	ReceiptID uuid.UUID `json:"receipt_id"`
}

type ReceiptReconcileResult struct {
	Status              string      `json:"status"`
	MatchedTransactions []uuid.UUID `json:"matched_transactions,omitempty"`
	Orphaned            bool        `json:"orphaned,omitempty"`
}

// ReceiptReconcileWorkflow parses a newly ingested receipt, watches for matching bank
// charges for up to 7 days (woken immediately by transactions_synced signals or a
// 12-hour fallback timer), and marks the receipt ORPHANED if unmatched at deadline.
func ReceiptReconcileWorkflow(ctx workflow.Context, input ReceiptReconcileInput) (*ReceiptReconcileResult, error) {
	var receiptActs *activities.ReceiptActivities
	actInput := activities.ReceiptActivityInput{
		SyncScope: input.SyncScope,
		ReceiptID: input.ReceiptID,
	}

	// 7m accommodates a 5m vision phase (visionPhaseBudget 305s) plus the
	// 60s-bounded local OCR fallback and DB I/O that follow it.
	parseCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 7 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	})
	if err := workflow.ExecuteActivity(parseCtx, receiptActs.ParseReceiptActivity, actInput).Get(parseCtx, nil); err != nil {
		return nil, err
	}

	matchCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    15 * time.Second,
			MaximumAttempts:    3,
		},
	})

	tryMatch := func() (*activities.TryMatchReceiptResult, error) {
		var res activities.TryMatchReceiptResult
		if err := workflow.ExecuteActivity(matchCtx, receiptActs.TryMatchReceiptActivity, actInput).Get(matchCtx, &res); err != nil {
			return nil, err
		}
		return &res, nil
	}

	res, err := tryMatch()
	if err != nil {
		return nil, err
	}
	if res.Matched || res.Terminal {
		return &ReceiptReconcileResult{
			Status:              res.Status,
			MatchedTransactions: res.MatchedTransactions,
		}, nil
	}

	syncedCh := workflow.GetSignalChannel(ctx, temporalinternal.SignalTransactionsSynced)
	resolvedCh := workflow.GetSignalChannel(ctx, temporalinternal.SignalReceiptResolved)
	deadline := workflow.Now(ctx).Add(receiptReconcileWindow)

	for workflow.Now(ctx).Before(deadline) {
		remaining := deadline.Sub(workflow.Now(ctx))
		checkWait := 12 * time.Hour
		if remaining < checkWait {
			checkWait = remaining
		}

		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		timerFuture := workflow.NewTimer(timerCtx, checkWait)

		resolved := false
		shouldMatch := false
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(resolvedCh, func(c workflow.ReceiveChannel, _ bool) {
			var v any
			c.Receive(ctx, &v)
			cancelTimer()
			resolved = true
		})
		sel.AddReceive(syncedCh, func(c workflow.ReceiveChannel, _ bool) {
			var v any
			c.Receive(ctx, &v)
			for c.ReceiveAsync(&v) {
				// Drain duplicate sync signals before running one match attempt.
			}
			cancelTimer()
			shouldMatch = true
		})
		sel.AddFuture(timerFuture, func(_ workflow.Future) {
			shouldMatch = true
		})
		sel.Select(ctx)

		if resolved {
			return &ReceiptReconcileResult{Status: "RESOLVED"}, nil
		}
		if shouldMatch && workflow.Now(ctx).Before(deadline) {
			mRes, mErr := tryMatch()
			if mErr != nil {
				return nil, mErr
			}
			if mRes.Matched || mRes.Terminal {
				return &ReceiptReconcileResult{
					Status:              mRes.Status,
					MatchedTransactions: mRes.MatchedTransactions,
				}, nil
			}
		}
	}

	if err := workflow.ExecuteActivity(matchCtx, receiptActs.MarkReceiptOrphanedActivity, actInput).Get(matchCtx, nil); err != nil {
		return nil, err
	}
	return &ReceiptReconcileResult{
		Status:   "ORPHANED",
		Orphaned: true,
	}, nil
}

// ReceiptReparseWorkflow force-reparses a single receipt (the "Re-run Parser"
// action) and immediately retries subset-sum matching, so a receipt that was
// ORPHANED or UNMATCHED because OCR failed or was stale can match as soon as
// the fresh parse lands. It intentionally does not watch or signal: the
// long-running ReceiptReconcileWorkflow for the same receipt keeps its own
// 7-day window, and a second one here would only duplicate history.
func ReceiptReparseWorkflow(ctx workflow.Context, input ReceiptReconcileInput) (*ReceiptReconcileResult, error) {
	var receiptActs *activities.ReceiptActivities
	actInput := activities.ReceiptActivityInput{
		SyncScope:    input.SyncScope,
		ReceiptID:    input.ReceiptID,
		ForceReparse: true,
	}

	// 7m accommodates a 5m vision phase (visionPhaseBudget 305s) plus the
	// 60s-bounded local OCR fallback and DB I/O that follow it.
	parseCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 7 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	})
	if err := workflow.ExecuteActivity(parseCtx, receiptActs.ParseReceiptActivity, actInput).Get(parseCtx, nil); err != nil {
		return nil, err
	}

	matchCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    15 * time.Second,
			MaximumAttempts:    3,
		},
	})
	var res activities.TryMatchReceiptResult
	if err := workflow.ExecuteActivity(matchCtx, receiptActs.TryMatchReceiptActivity, actInput).Get(matchCtx, &res); err != nil {
		return nil, err
	}
	return &ReceiptReconcileResult{
		Status:              res.Status,
		MatchedTransactions: res.MatchedTransactions,
	}, nil
}
