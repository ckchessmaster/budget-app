package workflows

import (
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/budget"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// MonthEndRolloverInput configures a per-workspace month-end rollover workflow execution.
// When SourceMonth is zero, the workflow deterministically rolls over the previous
// calendar month relative to workflow.Now(ctx).
type MonthEndRolloverInput struct {
	temporalinternal.SyncScope
	SourceMonth  time.Time `json:"source_month,omitempty"`
	SkipRollover bool      `json:"skip_rollover,omitempty"`
}

// MonthEndRolloverWorkflow runs at month boundary (0 0 1 * * UTC) for a scoped workspace
// to evaluate category rollovers, freeze M+1 monthly_category_budgets baselines, record
// sweep audits, and persist cash/credit-card deficit interlocks.
func MonthEndRolloverWorkflow(ctx workflow.Context, input MonthEndRolloverInput) (*activities.WorkspaceRolloverResult, error) {
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError("workspace_id and user_id are required", "InvalidRolloverInput", nil)
	}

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

	var sourceMonth time.Time
	if input.SourceMonth.IsZero() {
		sourceMonth = budget.NormalizeYearMonth(workflow.Now(ctx)).AddDate(0, -1, 0)
	} else {
		sourceMonth = budget.NormalizeYearMonth(input.SourceMonth)
	}

	var stripeActivities *activities.StripeActivities
	var activeStripeIDs []uuid.UUID
	if err := workflow.ExecuteActivity(ctx, stripeActivities.ListActiveStripeAccountsActivity, input.SyncScope).Get(ctx, &activeStripeIDs); err != nil {
		workflow.GetLogger(ctx).Warn("failed to list active Stripe accounts before rollover; continuing", "error", err)
	} else {
		for _, stripeAcctID := range activeStripeIDs {
			var refreshRes activities.RefreshStripeBalanceResult
			if err := workflow.ExecuteActivity(ctx, stripeActivities.RefreshStripeBalanceActivity, activities.RefreshStripeBalanceInput{
				SyncScope:       input.SyncScope,
				StripeAccountID: stripeAcctID,
			}).Get(ctx, &refreshRes); err != nil {
				workflow.GetLogger(ctx).Warn("monthly Stripe balance refresh failed; continuing rollover", "stripe_account_id", stripeAcctID, "error", err)
			} else if refreshRes.Warning != "" {
				workflow.GetLogger(ctx).Warn("monthly Stripe balance refresh warning", "stripe_account_id", stripeAcctID, "warning", refreshRes.Warning)
			}
		}
	}

	var rolloverActivities *activities.RolloverActivities
	var wsRes activities.WorkspaceRolloverResult
	if err := workflow.ExecuteActivity(ctx, rolloverActivities.ExecuteWorkspaceRolloverActivity, activities.ExecuteWorkspaceRolloverInput{
		SyncScope:    input.SyncScope,
		SourceMonth:  sourceMonth,
		SkipRollover: input.SkipRollover,
	}).Get(ctx, &wsRes); err != nil {
		return nil, err
	}

	// Re-evaluate Privacy card guardrails now that the new month's monthly_category_budgets
	// baselines are committed: app-paused cards resume when the new month's Remaining
	// balance is positive. Non-fatal by design — a guardrail failure must never fail or
	// roll back a committed month-end rollover. Version-gated so executions that started
	// before this patch replay cleanly on the pre-patch body.
	if workflow.GetVersion(ctx, "privacy-guardrail-sync", workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		var pa *activities.PrivacyActivities
		var catIDs []uuid.UUID
		if err := workflow.ExecuteActivity(ctx, pa.ListGuardrailCategoryIDsActivity, input.SyncScope).Get(ctx, &catIDs); err != nil {
			workflow.GetLogger(ctx).Warn("privacy guardrail sync failed after month-end rollover; continuing", "error", err)
		} else if len(catIDs) > 0 {
			var gRes activities.PrivacyGuardrailSyncResult
			if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
				SyncScope:   input.SyncScope,
				CategoryIDs: catIDs,
			}).Get(ctx, &gRes); err != nil {
				workflow.GetLogger(ctx).Warn("privacy guardrail sync failed after month-end rollover; continuing", "error", err)
			}
		}
	}

	return &wsRes, nil
}
