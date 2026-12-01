package workflows

import (
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

type PlaidSyncInput struct {
	temporalinternal.SyncScope
	PlaidItemID uuid.UUID `json:"plaid_item_id"`
}

type PlaidSyncResult struct {
	FetchedCount         int      `json:"fetched_count"`
	AddedCount           int      `json:"added_count"`
	ModifiedCount        int      `json:"modified_count"`
	RemovedCount         int      `json:"removed_count"`
	SettledCount         int      `json:"settled_count"`
	ManualMatchedCount   int      `json:"manual_matched_count"`
	TransfersLinked      int      `json:"transfers_linked"`
	NormalizedCount      int      `json:"normalized_count"`
	AutoCategorizedCount int      `json:"auto_categorized_count,omitempty"`
	NotificationsSent    int      `json:"notifications_sent,omitempty"`
	Warnings             []string `json:"warnings,omitempty"`
}

// PlaidSyncWorkflow orchestrates syncing a single Plaid Item (/transactions/sync),
// detecting cross-account & Venmo transfers, normalizing merchants, applying categorization
// rules, and evaluating alert notifications.
func PlaidSyncWorkflow(ctx workflow.Context, input PlaidSyncInput) (*PlaidSyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 3 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    3 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var plaidActivities *activities.PlaidActivities
	var bankActivities *activities.BankActivities
	var receiptActivities *activities.ReceiptActivities

	var syncRes activities.PlaidSyncResult
	if err := workflow.ExecuteActivity(ctx, plaidActivities.SyncPlaidItemActivity, activities.SyncPlaidItemInput{
		SyncScope:   input.SyncScope,
		PlaidItemID: input.PlaidItemID,
	}).Get(ctx, &syncRes); err != nil {
		return nil, err
	}

	var linked int
	if err := workflow.ExecuteActivity(ctx, bankActivities.DetectAndLinkTransfersActivity, input.SyncScope).Get(ctx, &linked); err != nil {
		return nil, err
	}

	var normalized int
	if err := workflow.ExecuteActivity(ctx, bankActivities.NormalizeMerchantsActivity, input.SyncScope).Get(ctx, &normalized); err != nil {
		return nil, err
	}

	var autoCategorized int
	if err := workflow.ExecuteActivity(ctx, bankActivities.ApplyCategorizationRulesActivity, input.SyncScope).Get(ctx, &autoCategorized); err != nil {
		return nil, err
	}

	warnings := append([]string(nil), syncRes.Warnings...)
	sigCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    1 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumAttempts:    2,
		},
	})
	if err := workflow.ExecuteActivity(sigCtx, receiptActivities.SignalPendingReceiptsActivity, input.SyncScope).Get(sigCtx, nil); err != nil {
		workflow.GetLogger(ctx).Warn("failed to signal pending receipt workflows after plaid sync", "error", err)
		warnings = append(warnings, "receipt signal failed")
	}
	notifCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    15 * time.Second,
			MaximumAttempts:    3,
		},
	})
	var notifRes notifications.EvaluationResult
	if err := workflow.ExecuteActivity(notifCtx, bankActivities.EvaluateNotificationsActivity, input.SyncScope).Get(notifCtx, &notifRes); err != nil {
		workflow.GetLogger(ctx).Warn("notification evaluation failed after plaid sync", "error", err)
		warnings = append(warnings, "notification evaluation failed")
	}

	return &PlaidSyncResult{
		FetchedCount:         syncRes.FetchedCount,
		AddedCount:           syncRes.AddedCount,
		ModifiedCount:        syncRes.ModifiedCount,
		RemovedCount:         syncRes.RemovedCount,
		SettledCount:         syncRes.SettledCount,
		ManualMatchedCount:   syncRes.ManualMatchedCount,
		TransfersLinked:      linked,
		NormalizedCount:      normalized,
		AutoCategorizedCount: autoCategorized,
		NotificationsSent:    notifRes.TotalSent(),
		Warnings:             warnings,
	}, nil
}
