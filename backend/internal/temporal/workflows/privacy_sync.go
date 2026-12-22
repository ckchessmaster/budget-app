package workflows

import (
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

type PrivacySyncInput struct {
	temporalinternal.SyncScope
}

type PrivacyWebhookInput struct {
	temporalinternal.SyncScope
	EventID uuid.UUID `json:"event_id"`
}

type PrivacyGuardrailSyncInput struct {
	temporalinternal.SyncScope
	CategoryIDs []uuid.UUID `json:"category_ids"`
}

type PrivacySyncResult struct {
	CardsSynced        int `json:"cards_synced"`
	TransactionsSynced int `json:"transactions_synced"`
	TransfersMatched   int `json:"transfers_matched"`
	GuardrailsUpdated  int `json:"guardrails_updated,omitempty"`
}

// PrivacySyncWorkflow pulls cards & transactions from Privacy.com and reconciles
// clearing transfers and affected envelope guardrails. Credentials are never passed
// in workflow inputs or results.
func PrivacySyncWorkflow(ctx workflow.Context, input PrivacySyncInput) (*PrivacySyncResult, error) {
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

	var pa *activities.PrivacyActivities
	var syncRes activities.PrivacySyncActivityResult
	if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyWorkspaceActivity, input.SyncScope).Get(ctx, &syncRes); err != nil {
		return nil, err
	}

	out := &PrivacySyncResult{
		CardsSynced:        syncRes.CardsSynced,
		TransactionsSynced: syncRes.TransactionsSynced,
		TransfersMatched:   syncRes.TransfersMatched,
	}

	if len(syncRes.AffectedCategoryIDs) > 0 {
		var gRes activities.PrivacyGuardrailSyncResult
		if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
			SyncScope:   input.SyncScope,
			CategoryIDs: syncRes.AffectedCategoryIDs,
		}).Get(ctx, &gRes); err != nil {
			workflow.GetLogger(ctx).Warn("privacy guardrail sync failed after privacy sync", "error", err)
		} else {
			out.GuardrailsUpdated = gRes.CardsUpdated
		}
	}

	return out, nil
}

// PrivacyWebhookWorkflow idempotently processes a single queued privacy_webhook_events row
// and updates guardrails for any affected category.
func PrivacyWebhookWorkflow(ctx workflow.Context, input PrivacyWebhookInput) (*PrivacySyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 60 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    4,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var pa *activities.PrivacyActivities
	var res activities.PrivacySyncActivityResult
	if err := workflow.ExecuteActivity(ctx, pa.ProcessPrivacyWebhookEventActivity, activities.ProcessPrivacyWebhookInput{
		SyncScope: input.SyncScope,
		EventID:   input.EventID,
	}).Get(ctx, &res); err != nil {
		return nil, err
	}

	out := &PrivacySyncResult{
		CardsSynced:        res.CardsSynced,
		TransactionsSynced: res.TransactionsSynced,
		TransfersMatched:   res.TransfersMatched,
	}

	if len(res.AffectedCategoryIDs) > 0 {
		var gRes activities.PrivacyGuardrailSyncResult
		if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
			SyncScope:   input.SyncScope,
			CategoryIDs: res.AffectedCategoryIDs,
		}).Get(ctx, &gRes); err != nil {
			workflow.GetLogger(ctx).Warn("privacy guardrail sync failed after webhook", "error", err)
		} else {
			out.GuardrailsUpdated = gRes.CardsUpdated
		}
	}

	return out, nil
}

// PrivacyGuardrailSyncWorkflow syncs whole-dollar spend limits and auto-pause/resume state
// for Privacy cards attached to the supplied categories against current-month Remaining balance.
func PrivacyGuardrailSyncWorkflow(ctx workflow.Context, input PrivacyGuardrailSyncInput) (*activities.PrivacyGuardrailSyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 60 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var pa *activities.PrivacyActivities
	var res activities.PrivacyGuardrailSyncResult
	if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   input.SyncScope,
		CategoryIDs: input.CategoryIDs,
	}).Get(ctx, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
