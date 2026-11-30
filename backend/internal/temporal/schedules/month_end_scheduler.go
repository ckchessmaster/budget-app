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
)

// DeleteWorkspaceRolloverSchedule removes any legacy automatic month-end rollover cron schedule
// for a workspace so month-end close & rollover remains strictly user-triggered.
func DeleteWorkspaceRolloverSchedule(ctx context.Context, c client.Client, workspaceID uuid.UUID) error {
	if c == nil || workspaceID == uuid.Nil {
		return nil
	}
	scheduleID := fmt.Sprintf("month-end-rollover-%s", workspaceID.String())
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

// TriggerMonthEndRolloverNow starts an immediate on-demand MonthEndRolloverWorkflow execution
// for a scoped workspace.
func TriggerMonthEndRolloverNow(ctx context.Context, c client.Client, scope temporalinternal.SyncScope, sourceMonth time.Time, skipRollover ...bool) (string, error) {
	if scope.WorkspaceID == uuid.Nil || scope.UserID == uuid.Nil {
		return "", errors.New("workspace_id and user_id are required to trigger month-end rollover")
	}

	skip := len(skipRollover) > 0 && skipRollover[0]
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("month-end-rollover-manual-%s-%d", scope.WorkspaceID.String(), time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.MonthEndRolloverWorkflow, workflows.MonthEndRolloverInput{
		SyncScope:    scope,
		SourceMonth:  sourceMonth,
		SkipRollover: skip,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}

// MonthEndRolloverStarter implements budget.CloseMonthWorkflow without introducing an import cycle.
type MonthEndRolloverStarter struct {
	Client client.Client
}

func (s MonthEndRolloverStarter) Start(ctx context.Context, scope temporalinternal.SyncScope, sourceMonth time.Time, skipRollover ...bool) (string, error) {
	return TriggerMonthEndRolloverNow(ctx, s.Client, scope, sourceMonth, skipRollover...)
}
