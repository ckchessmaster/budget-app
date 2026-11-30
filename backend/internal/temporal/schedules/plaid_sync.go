package schedules

import (
	"context"
	"fmt"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/google/uuid"
	"go.temporal.io/sdk/client"
)

// PlaidSyncStarter launches PlaidSyncWorkflow executions for a workspace item
// and ensures the workspace's 6-hour fallback sync schedule exists.
type PlaidSyncStarter struct {
	Client client.Client
}

func (s PlaidSyncStarter) StartItemSync(ctx context.Context, scope temporalinternal.SyncScope, plaidItemID uuid.UUID) (string, error) {
	if err := EnsureWorkspaceSyncSchedule(ctx, s.Client, scope); err != nil {
		// Fallback schedule is convenience; on-demand/webhook sync must still proceed.
		_ = err
	}
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("plaid-sync-%s-%s-%d", scope.WorkspaceID.String(), plaidItemID.String()[:8], time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.PlaidSyncWorkflow, workflows.PlaidSyncInput{
		SyncScope:   scope,
		PlaidItemID: plaidItemID,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}
