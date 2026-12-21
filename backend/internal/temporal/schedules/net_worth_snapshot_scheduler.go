package schedules

import (
	"context"
	"errors"
	"fmt"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
)

// EnsureWorkspaceNetWorthSchedule registers the monthly net worth snapshot cron schedule
// (0 0 1 * * UTC with 15m jitter) for a workspace.
func EnsureWorkspaceNetWorthSchedule(ctx context.Context, c client.Client, scope temporalinternal.SyncScope) error {
	if c == nil || scope.WorkspaceID == uuid.Nil || scope.UserID == uuid.Nil {
		return nil
	}

	scheduleID := fmt.Sprintf("net-worth-snapshot-%s", scope.WorkspaceID.String())
	_, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: scheduleID,
		Spec: client.ScheduleSpec{
			CronExpressions: []string{"0 0 1 * *"},
			Jitter:          15 * time.Minute,
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        fmt.Sprintf("net-worth-snapshot-wf-%s", scope.WorkspaceID.String()),
			Workflow:  workflows.NetWorthSnapshotWorkflow,
			TaskQueue: temporalinternal.TaskQueue,
			Args:      []any{workflows.NetWorthSnapshotInput{SyncScope: scope}},
		},
	})
	if err != nil {
		// The SDK maps the server's WorkflowExecutionAlreadyStarted to the
		// ErrScheduleAlreadyRunning sentinel, which is not a *serviceerror.
		// Matching only AlreadyExists turned every second ensure call into a
		// WARN line on the insights path.
		var alreadyExists *serviceerror.AlreadyExists
		if errors.As(err, &alreadyExists) || errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
			return nil
		}
		return err
	}
	return nil
}

// DeleteWorkspaceNetWorthSchedule removes the monthly net worth snapshot schedule for a workspace.
func DeleteWorkspaceNetWorthSchedule(ctx context.Context, c client.Client, workspaceID uuid.UUID) error {
	if c == nil || workspaceID == uuid.Nil {
		return nil
	}
	scheduleID := fmt.Sprintf("net-worth-snapshot-%s", workspaceID.String())
	err := c.ScheduleClient().GetHandle(ctx, scheduleID).Delete(ctx)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return nil
		}
		return err
	}
	return nil
}

// NetWorthSnapshotScheduler implements insights.SnapshotScheduler without introducing an import cycle.
type NetWorthSnapshotScheduler struct {
	Client client.Client
}

func (s NetWorthSnapshotScheduler) EnsureWorkspaceSnapshotSchedule(ctx context.Context, scope temporalinternal.SyncScope) error {
	return EnsureWorkspaceNetWorthSchedule(ctx, s.Client, scope)
}
