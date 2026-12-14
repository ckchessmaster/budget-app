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

type StripeSyncInput struct {
	temporalinternal.SyncScope
	StripeAccountID uuid.UUID `json:"stripe_account_id"`
}

type StripeSyncResult struct {
	FetchedCount         int      `json:"fetched_count"`
	AddedCount           int      `json:"added_count"`
	UpdatedCount         int      `json:"updated_count"`
	VoidedCount          int      `json:"voided_count"`
	SettledCount         int      `json:"settled_count"`
	ManualMatchedCount   int      `json:"manual_matched_count"`
	TransfersLinked      int      `json:"transfers_linked"`
	NormalizedCount      int      `json:"normalized_count"`
	AutoCategorizedCount int      `json:"auto_categorized_count,omitempty"`
	NotificationsSent    int      `json:"notifications_sent,omitempty"`
	Warnings             []string `json:"warnings,omitempty"`
}

// StripeSyncWorkflow orchestrates syncing a single Stripe Financial Connections account
// via transactions.list, detecting cross-account & Venmo transfers, normalizing merchants,
// applying categorization rules, signaling pending receipts, and evaluating alert notifications.
func StripeSyncWorkflow(ctx workflow.Context, input StripeSyncInput) (*StripeSyncResult, error) {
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

	var stripeActivities *activities.StripeActivities
	var bankActivities *activities.BankActivities
	var receiptActivities *activities.ReceiptActivities

	var syncRes activities.StripeSyncResult
	if err := workflow.ExecuteActivity(ctx, stripeActivities.SyncStripeAccountActivity, activities.SyncStripeAccountInput{
		SyncScope:       input.SyncScope,
		StripeAccountID: input.StripeAccountID,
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
		workflow.GetLogger(ctx).Warn("failed to signal pending receipt workflows after stripe sync", "error", err)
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
		workflow.GetLogger(ctx).Warn("notification evaluation failed after stripe sync", "error", err)
		warnings = append(warnings, "notification evaluation failed")
	}

	return &StripeSyncResult{
		FetchedCount:         syncRes.FetchedCount,
		AddedCount:           syncRes.AddedCount,
		UpdatedCount:         syncRes.UpdatedCount,
		VoidedCount:          syncRes.VoidedCount,
		SettledCount:         syncRes.SettledCount,
		ManualMatchedCount:   syncRes.ManualMatchedCount,
		TransfersLinked:      linked,
		NormalizedCount:      normalized,
		AutoCategorizedCount: autoCategorized,
		NotificationsSent:    notifRes.TotalSent(),
		Warnings:             warnings,
	}, nil
}
