package workflows

import (
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

type BankSyncInput struct {
	temporalinternal.SyncScope
}

type BankSyncResult struct {
	FetchedCount           int      `json:"fetched_count"`
	InsertedCount          int      `json:"inserted_count"`
	SettledCount           int      `json:"settled_count"`
	RetroactiveMergedCount int      `json:"retroactive_merged_count,omitempty"`
	PrunedPendingCount     int      `json:"pruned_pending_count,omitempty"`
	ManualMatchedCount     int      `json:"manual_matched_count"`
	PlaidAddedCount        int      `json:"plaid_added_count,omitempty"`
	PlaidModifiedCount     int      `json:"plaid_modified_count,omitempty"`
	PlaidRemovedCount      int      `json:"plaid_removed_count,omitempty"`
	StripeAddedCount       int      `json:"stripe_added_count,omitempty"`
	StripeUpdatedCount     int      `json:"stripe_updated_count,omitempty"`
	TransfersLinked        int      `json:"transfers_linked"`
	NormalizedCount        int      `json:"normalized_count"`
	AutoCategorizedCount   int      `json:"auto_categorized_count,omitempty"`
	NotificationsSent      int      `json:"notifications_sent,omitempty"`
	Warnings               []string `json:"warnings,omitempty"`
}

// BankSyncWorkflow orchestrates fetching SimpleFIN data and active Plaid items,
// persisting/reconciling transactions, detecting cross-account & Venmo transfers,
// normalizing merchant names, applying categorization rules, and evaluating alert triggers.
func BankSyncWorkflow(ctx workflow.Context, input BankSyncInput) (*BankSyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    3 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var bankActivities *activities.BankActivities
	var plaidActivities *activities.PlaidActivities
	var stripeActivities *activities.StripeActivities
	var privacyActivities *activities.PrivacyActivities
	var receiptActivities *activities.ReceiptActivities

	recordFailure := func(syncErr error) {
		failCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 15 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    1 * time.Second,
				BackoffCoefficient: 2.0,
				MaximumAttempts:    2,
			},
		})
		if err := workflow.ExecuteActivity(failCtx, bankActivities.RecordSyncFailureActivity, activities.RecordSyncFailureInput{
			SyncScope:    input.SyncScope,
			ErrorMessage: syncErr.Error(),
		}).Get(failCtx, nil); err != nil {
			workflow.GetLogger(ctx).Warn("failed to record SimpleFIN sync failure status", "error", err)
		}
	}

	// A workspace the caller can no longer see — deleted, or a demo sandbox hidden
	// by a demo-mode toggle — exits cleanly instead of running the full pipeline.
	// Orphaned per-workspace schedules outlive their workspace when cleanup missed
	// them, and every downstream activity would then match zero rows under FORCE
	// RLS while logging warnings that bury real sync failures. The schedule is left
	// in place: a demo sandbox can be hidden and re-enabled.
	var visible bool
	if err := workflow.ExecuteActivity(ctx, bankActivities.CheckWorkspaceVisibleActivity, input.SyncScope).Get(ctx, &visible); err != nil {
		recordFailure(err)
		return nil, err
	}
	if !visible {
		workflow.GetLogger(ctx).Info("workspace not visible under RLS; skipping bank sync",
			"workspace_id", input.WorkspaceID)
		return &BankSyncResult{}, nil
	}

	// The SimpleFIN fetch is the only step that dials an external bank API, and
	// transient DNS or upstream blips (CoreDNS "server misbehaving", a bank 5xx
	// window) routinely outlast a short retry ladder. This dedicated policy gives
	// the fetch ~5 minutes of retries so a blip recovers on its own instead of
	// recording a sync failure that stands until the next 6-hour run.
	fetchCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    10 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    2 * time.Minute,
			MaximumAttempts:    5,
		},
	})
	var data *simplefin.DataResponse
	if err := workflow.ExecuteActivity(fetchCtx, bankActivities.FetchSimpleFINDataActivity, input.SyncScope).Get(fetchCtx, &data); err != nil {
		recordFailure(err)
		return nil, err
	}

	var persistRes activities.PersistTransactionsResult
	if err := workflow.ExecuteActivity(ctx, bankActivities.PersistTransactionsActivity, activities.PersistTransactionsInput{
		SyncScope: input.SyncScope,
		Data:      data,
	}).Get(ctx, &persistRes); err != nil {
		recordFailure(err)
		return nil, err
	}

	warnings := append([]string(nil), persistRes.Warnings...)

	var plaidItemIDs []uuid.UUID
	if err := workflow.ExecuteActivity(ctx, plaidActivities.ListActivePlaidItemsActivity, input.SyncScope).Get(ctx, &plaidItemIDs); err != nil {
		workflow.GetLogger(ctx).Warn("failed to list active Plaid items", "error", err)
		warnings = append(warnings, "plaid item discovery failed")
	}

	var plaidFetched, plaidAdded, plaidModified, plaidRemoved, plaidSettled, plaidManual int
	for _, itemID := range plaidItemIDs {
		var pRes activities.PlaidSyncResult
		if err := workflow.ExecuteActivity(ctx, plaidActivities.SyncPlaidItemActivity, activities.SyncPlaidItemInput{
			SyncScope:   input.SyncScope,
			PlaidItemID: itemID,
		}).Get(ctx, &pRes); err != nil {
			workflow.GetLogger(ctx).Warn("Plaid item sync failed during BankSyncWorkflow", "plaid_item_id", itemID, "error", err)
			warnings = append(warnings, fmt.Sprintf("Plaid item %s sync failed: %v", itemID.String()[:8], err))
			continue
		}
		plaidFetched += pRes.FetchedCount
		plaidAdded += pRes.AddedCount
		plaidModified += pRes.ModifiedCount
		plaidRemoved += pRes.RemovedCount
		plaidSettled += pRes.SettledCount
		plaidManual += pRes.ManualMatchedCount
		warnings = append(warnings, pRes.Warnings...)
	}

	var stripeAccountIDs []uuid.UUID
	if err := workflow.ExecuteActivity(ctx, stripeActivities.ListActiveStripeAccountsActivity, input.SyncScope).Get(ctx, &stripeAccountIDs); err != nil {
		workflow.GetLogger(ctx).Warn("failed to list active Stripe accounts", "error", err)
		warnings = append(warnings, "stripe account discovery failed")
	}

	var stripeFetched, stripeAdded, stripeUpdated, stripeSettled, stripeManual int
	for _, stripeAcctID := range stripeAccountIDs {
		var sRes activities.StripeSyncResult
		if err := workflow.ExecuteActivity(ctx, stripeActivities.SyncStripeAccountActivity, activities.SyncStripeAccountInput{
			SyncScope:       input.SyncScope,
			StripeAccountID: stripeAcctID,
		}).Get(ctx, &sRes); err != nil {
			workflow.GetLogger(ctx).Warn("Stripe account sync failed during BankSyncWorkflow", "stripe_account_id", stripeAcctID, "error", err)
			warnings = append(warnings, fmt.Sprintf("Stripe account %s sync failed: %v", stripeAcctID.String()[:8], err))
			continue
		}
		stripeFetched += sRes.FetchedCount
		stripeAdded += sRes.AddedCount
		stripeUpdated += sRes.UpdatedCount
		stripeSettled += sRes.SettledCount
		stripeManual += sRes.ManualMatchedCount
		warnings = append(warnings, sRes.Warnings...)
	}

	var privacyEnabled bool
	if err := workflow.ExecuteActivity(ctx, privacyActivities.CheckPrivacyEnabledActivity, input.SyncScope).Get(ctx, &privacyEnabled); err != nil {
		workflow.GetLogger(ctx).Warn("failed to check Privacy.com connection during bank sync", "error", err)
		warnings = append(warnings, "privacy connection check failed")
	} else if privacyEnabled {
		var pRes activities.PrivacySyncActivityResult
		if err := workflow.ExecuteActivity(ctx, privacyActivities.SyncPrivacyWorkspaceActivity, input.SyncScope).Get(ctx, &pRes); err != nil {
			workflow.GetLogger(ctx).Warn("Privacy.com sync failed during BankSyncWorkflow", "error", err)
			warnings = append(warnings, "privacy sync failed")
		} else if len(pRes.AffectedCategoryIDs) > 0 {
			if err := workflow.ExecuteActivity(ctx, privacyActivities.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
				SyncScope:   input.SyncScope,
				CategoryIDs: pRes.AffectedCategoryIDs,
			}).Get(ctx, nil); err != nil {
				workflow.GetLogger(ctx).Warn("Privacy.com guardrail sync failed during BankSyncWorkflow", "error", err)
			}
		}
	}

	var linked int
	if err := workflow.ExecuteActivity(ctx, bankActivities.DetectAndLinkTransfersActivity, input.SyncScope).Get(ctx, &linked); err != nil {
		recordFailure(err)
		return nil, err
	}

	var normalized int
	if err := workflow.ExecuteActivity(ctx, bankActivities.NormalizeMerchantsActivity, input.SyncScope).Get(ctx, &normalized); err != nil {
		recordFailure(err)
		return nil, err
	}

	var autoCategorized int
	if err := workflow.ExecuteActivity(ctx, bankActivities.ApplyCategorizationRulesActivity, input.SyncScope).Get(ctx, &autoCategorized); err != nil {
		recordFailure(err)
		return nil, err
	}

	sigCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    1 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumAttempts:    2,
		},
	})
	if err := workflow.ExecuteActivity(sigCtx, receiptActivities.SignalPendingReceiptsActivity, input.SyncScope).Get(sigCtx, nil); err != nil {
		workflow.GetLogger(ctx).Warn("failed to signal pending receipt workflows after bank sync", "error", err)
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
		workflow.GetLogger(ctx).Warn("notification evaluation failed after bank sync", "error", err)
		warnings = append(warnings, "notification evaluation failed")
	}

	return &BankSyncResult{
		FetchedCount:           persistRes.FetchedCount + plaidFetched + stripeFetched,
		InsertedCount:          persistRes.InsertedCount + plaidAdded + stripeAdded,
		SettledCount:           persistRes.SettledCount + plaidSettled + stripeSettled,
		RetroactiveMergedCount: persistRes.RetroactiveMergedCount,
		PrunedPendingCount:     persistRes.PrunedPendingCount,
		ManualMatchedCount:     persistRes.ManualMatchedCount + plaidManual + stripeManual,
		PlaidAddedCount:        plaidAdded,
		PlaidModifiedCount:     plaidModified,
		PlaidRemovedCount:      plaidRemoved,
		StripeAddedCount:       stripeAdded,
		StripeUpdatedCount:     stripeUpdated,
		TransfersLinked:        linked,
		NormalizedCount:        normalized,
		AutoCategorizedCount:   autoCategorized,
		NotificationsSent:      notifRes.TotalSent(),
		Warnings:               warnings,
	}, nil
}
