package workflows

import (
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// FeedMigrationPreviewInput carries scope, target provider, and proposed account mappings.
// Credentials are never placed in workflow inputs; the activity reads and decrypts them
// inside an RLS-scoped workspace transaction.
type FeedMigrationPreviewInput struct {
	temporalinternal.SyncScope
	TargetProvider  string                                   `json:"target_provider"` // "plaid" | "simplefin"
	PlaidItemID     *uuid.UUID                               `json:"plaid_item_id,omitempty"`
	CutoverOverride *time.Time                               `json:"cutover_override,omitempty"`
	Mappings        []activities.FeedMigrationAccountMapping `json:"mappings"`
}

// FeedMigrationPreviewWorkflow runs a single read-only dry-run migration preview against
// the target provider (SimpleFIN or Plaid) without modifying any database rows or
// persisting sync cursors.
//
// MaximumAttempts is deliberately 1: upstream calls should immediately surface any error
// or rate limit to the user rather than retrying in the background.
func FeedMigrationPreviewWorkflow(
	ctx workflow.Context,
	input FeedMigrationPreviewInput,
) (*activities.FeedMigrationPreviewResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 90 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 1,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var migrationActivities *activities.FeedMigrationActivities
	var result *activities.FeedMigrationPreviewResult
	err := workflow.ExecuteActivity(ctx, migrationActivities.PreviewFeedMigrationActivity, activities.FeedMigrationPreviewActivityInput{
		SyncScope:       input.SyncScope,
		TargetProvider:  input.TargetProvider,
		PlaidItemID:     input.PlaidItemID,
		CutoverOverride: input.CutoverOverride,
		Mappings:        input.Mappings,
	}).Get(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}
