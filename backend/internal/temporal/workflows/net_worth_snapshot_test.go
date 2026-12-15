package workflows

import (
	"errors"
	"testing"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

func TestNetWorthSnapshotWorkflow_Unit(t *testing.T) {
	t.Run("scheduled run infers previous month from workflow.Now(ctx)", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		env.SetStartTime(time.Date(2026, 12, 1, 0, 5, 0, 0, time.UTC))

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}
		expectedMonth := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

		var acts *activities.NetWorthSnapshotActivities
		env.OnActivity(acts.CaptureNetWorthSnapshotActivity, mock.Anything, activities.CaptureNetWorthSnapshotInput{
			SyncScope:     scope,
			SnapshotMonth: expectedMonth,
		}).Return(&activities.CaptureNetWorthSnapshotResult{
			WorkspaceID:   scope.WorkspaceID,
			SnapshotMonth: expectedMonth,
			TotalAssets:   decimal.NewFromFloat(525750.00),
			TotalDebt:     decimal.NewFromFloat(285745.20),
			NetWorth:      decimal.NewFromFloat(240004.80),
		}, nil).Once()

		env.ExecuteWorkflow(NetWorthSnapshotWorkflow, NetWorthSnapshotInput{
			SyncScope: scope,
		})
		if !env.IsWorkflowCompleted() {
			t.Fatalf("expected workflow to complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var res activities.CaptureNetWorthSnapshotResult
		if err := env.GetWorkflowResult(&res); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		if !res.SnapshotMonth.Equal(expectedMonth) {
			t.Fatalf("SnapshotMonth = %v, want %v", res.SnapshotMonth, expectedMonth)
		}
		if !res.NetWorth.Equal(decimal.NewFromFloat(240004.80)) {
			t.Fatalf("NetWorth = %s, want 240004.80", res.NetWorth)
		}
		env.AssertExpectations(t)
	})

	t.Run("explicit SnapshotMonth is normalized to first of month", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}
		normalized := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

		var acts *activities.NetWorthSnapshotActivities
		env.OnActivity(acts.CaptureNetWorthSnapshotActivity, mock.Anything, activities.CaptureNetWorthSnapshotInput{
			SyncScope:     scope,
			SnapshotMonth: normalized,
		}).Return(&activities.CaptureNetWorthSnapshotResult{
			WorkspaceID:   scope.WorkspaceID,
			SnapshotMonth: normalized,
			NetWorth:      decimal.NewFromFloat(10000.00),
		}, nil).Once()

		env.ExecuteWorkflow(NetWorthSnapshotWorkflow, NetWorthSnapshotInput{
			SyncScope:     scope,
			SnapshotMonth: time.Date(2026, 9, 22, 18, 0, 0, 0, time.UTC),
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		env.AssertExpectations(t)
	})

	t.Run("missing scope fails with non-retryable InvalidSnapshotInput", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		env.ExecuteWorkflow(NetWorthSnapshotWorkflow, NetWorthSnapshotInput{})
		err := env.GetWorkflowError()
		if err == nil {
			t.Fatalf("expected error for empty SyncScope")
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Type() != "InvalidSnapshotInput" {
			t.Fatalf("expected non-retryable InvalidSnapshotInput, got %v", err)
		}
	})
}
