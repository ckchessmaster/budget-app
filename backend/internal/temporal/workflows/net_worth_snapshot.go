package workflows

import (
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/insights"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// NetWorthSnapshotInput configures a per-workspace monthly net worth snapshot workflow execution.
// When SnapshotMonth is zero, the workflow deterministically snapshots the just-ended previous
// calendar month relative to workflow.Now(ctx).
type NetWorthSnapshotInput struct {
	temporalinternal.SyncScope
	SnapshotMonth time.Time `json:"snapshot_month,omitempty"`
}

// NetWorthSnapshotWorkflow runs at month boundary (0 0 1 * * UTC) for a scoped workspace
// to capture a durable monthly balance-sheet snapshot under FORCE RLS.
func NetWorthSnapshotWorkflow(ctx workflow.Context, input NetWorthSnapshotInput) (*activities.CaptureNetWorthSnapshotResult, error) {
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError("workspace_id and user_id are required", "InvalidSnapshotInput", nil)
	}

	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 1 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    3 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var snapshotMonth time.Time
	if input.SnapshotMonth.IsZero() {
		snapshotMonth = insights.NormalizeSnapshotMonth(workflow.Now(ctx)).AddDate(0, -1, 0)
	} else {
		snapshotMonth = insights.NormalizeSnapshotMonth(input.SnapshotMonth)
	}

	var snapshotActivities *activities.NetWorthSnapshotActivities
	var res activities.CaptureNetWorthSnapshotResult
	if err := workflow.ExecuteActivity(ctx, snapshotActivities.CaptureNetWorthSnapshotActivity, activities.CaptureNetWorthSnapshotInput{
		SyncScope:     input.SyncScope,
		SnapshotMonth: snapshotMonth,
	}).Get(ctx, &res); err != nil {
		return nil, err
	}

	return &res, nil
}
