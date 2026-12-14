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

// StripeSyncStarter launches StripeSyncWorkflow executions for a workspace account
// and ensures the workspace's 6-hour fallback sync schedule exists.
type StripeSyncStarter struct {
	Client client.Client
}

func (s StripeSyncStarter) StartAccountSync(ctx context.Context, scope temporalinternal.SyncScope, stripeAccountID uuid.UUID) (string, error) {
	if err := EnsureWorkspaceSyncSchedule(ctx, s.Client, scope); err != nil {
		// Fallback schedule is convenience; on-demand/webhook sync must still proceed.
		_ = err
	}
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("stripe-sync-%s-%s-%d", scope.WorkspaceID.String(), stripeAccountID.String()[:8], time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.StripeSyncWorkflow, workflows.StripeSyncInput{
		SyncScope:       scope,
		StripeAccountID: stripeAccountID,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}
