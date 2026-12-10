package schedules

import (
	"context"
	"fmt"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/google/uuid"
	"go.temporal.io/sdk/client"
)

// FeedMigrationPreviewStarter starts a read-only FeedMigrationPreviewWorkflow on
// budget-sync-queue. The workflow ID embeds workspaceID so the shared status endpoint
// authorizes reads automatically.
type FeedMigrationPreviewStarter struct {
	Client client.Client
}

func (s FeedMigrationPreviewStarter) StartPreview(
	ctx context.Context,
	scope temporalinternal.SyncScope,
	targetProvider string,
	plaidItemID *uuid.UUID,
	cutoverOverride *time.Time,
	mappings []activities.FeedMigrationAccountMapping,
) (string, error) {
	if s.Client == nil {
		return "", fmt.Errorf("temporal client is not configured")
	}

	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("feed-migration-preview-%s-%d", scope.WorkspaceID.String(), time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.FeedMigrationPreviewWorkflow, workflows.FeedMigrationPreviewInput{
		SyncScope:       scope,
		TargetProvider:  targetProvider,
		PlaidItemID:     plaidItemID,
		CutoverOverride: cutoverOverride,
		Mappings:        mappings,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}
