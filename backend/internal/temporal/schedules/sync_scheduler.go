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

// EnsureWorkspaceSyncSchedule registers a 6-hour recurring schedule (with 15m jitter)
// for BankSyncWorkflow on the workspace.
func EnsureWorkspaceSyncSchedule(ctx context.Context, c client.Client, scope temporalinternal.SyncScope) error {
	workspaceID := scope.WorkspaceID
	scheduleID := fmt.Sprintf("bank-sync-%s", workspaceID.String())

	_, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: scheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{
				{Every: 6 * time.Hour},
			},
			Jitter: 15 * time.Minute,
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        fmt.Sprintf("bank-sync-wf-%s", workspaceID.String()),
			Workflow:  workflows.BankSyncWorkflow,
			TaskQueue: temporalinternal.TaskQueue,
			Args:      []any{workflows.BankSyncInput{SyncScope: scope}},
		},
	})
	if err != nil {
		// The SDK maps the server's WorkflowExecutionAlreadyStarted to the
		// ErrScheduleAlreadyRunning sentinel, which is not a *serviceerror.
		var alreadyExists *serviceerror.AlreadyExists
		if errors.As(err, &alreadyExists) || errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
			return nil
		}
		return err
	}
	return nil
}

// TriggerSyncNow starts an immediate on-demand BankSyncWorkflow execution.
func TriggerSyncNow(ctx context.Context, c client.Client, scope temporalinternal.SyncScope) (string, error) {
	workspaceID := scope.WorkspaceID
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("bank-sync-manual-%s-%d", workspaceID.String(), time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.BankSyncWorkflow, workflows.BankSyncInput{SyncScope: scope})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}

// DeleteWorkspaceSchedules removes all recurring Temporal schedules associated with a workspace
// (bank-sync, month-end-rollover, net-worth-snapshot, and privacy-guardrail-monthly),
// ignoring NotFound errors.
func DeleteWorkspaceSchedules(ctx context.Context, c client.Client, workspaceID uuid.UUID) error {
	if c == nil || workspaceID == uuid.Nil {
		return nil
	}
	prefixes := []string{
		"bank-sync-",
		"month-end-rollover-",
		"net-worth-snapshot-",
		"privacy-guardrail-monthly-",
	}
	var firstErr error
	for _, prefix := range prefixes {
		scheduleID := prefix + workspaceID.String()
		if err := c.ScheduleClient().GetHandle(ctx, scheduleID).Delete(ctx); err != nil {
			var notFound *serviceerror.NotFound
			if errors.As(err, &notFound) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("failed to delete schedule %s: %w", scheduleID, err)
			}
		}
	}
	return firstErr
}

// WorkspaceScheduleCleaner implements admin.ScheduleCleaner without introducing an import cycle.
type WorkspaceScheduleCleaner struct {
	Client client.Client
}

func (s WorkspaceScheduleCleaner) DeleteWorkspaceSchedules(ctx context.Context, workspaceID uuid.UUID) error {
	return DeleteWorkspaceSchedules(ctx, s.Client, workspaceID)
}
