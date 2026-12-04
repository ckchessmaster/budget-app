package workflows

import (
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// SimpleFINProbeInput is a scope plus read-only probe options. No credentials are ever
// placed in workflow inputs.
type SimpleFINProbeInput struct {
	temporalinternal.SyncScope
	Mode         simplefin.ProbeMode `json:"mode"`
	LookbackDays int                 `json:"lookback_days,omitempty"`
}

// SimpleFINProbeWorkflow runs a single read-only diagnostic request against the workspace's
// SimpleFIN bridge and compares the live response against persisted accounts/transactions.
//
// MaximumAttempts is deliberately 1: SimpleFIN Bridge enforces a ~24 requests/day quota,
// and a diagnostic probe should immediately surface whatever the bridge returned rather
// than retrying in the background.
func SimpleFINProbeWorkflow(ctx workflow.Context, input SimpleFINProbeInput) (*activities.SimpleFINProbeResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 90 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 1,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var bankActivities *activities.BankActivities
	var result *activities.SimpleFINProbeResult
	err := workflow.ExecuteActivity(ctx, bankActivities.ProbeSimpleFINActivity, activities.SimpleFINProbeActivityInput{
		SyncScope:    input.SyncScope,
		Mode:         input.Mode,
		LookbackDays: input.LookbackDays,
	}).Get(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}
