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

// PrivacyStarter launches Privacy.com Temporal workflows without introducing import cycles.
type PrivacyStarter struct {
	Client client.Client
}

func (s PrivacyStarter) StartSync(ctx context.Context, scope temporalinternal.SyncScope) (string, error) {
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("privacy-sync-%s-%d", scope.WorkspaceID.String(), time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.PrivacySyncWorkflow, workflows.PrivacySyncInput{
		SyncScope: scope,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}

func (s PrivacyStarter) StartWebhook(ctx context.Context, scope temporalinternal.SyncScope, eventID uuid.UUID) (string, error) {
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("privacy-webhook-%s-%s", scope.WorkspaceID.String(), eventID.String()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.PrivacyWebhookWorkflow, workflows.PrivacyWebhookInput{
		SyncScope: scope,
		EventID:   eventID,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}

func (s PrivacyStarter) StartGuardrailSync(ctx context.Context, scope temporalinternal.SyncScope, categoryIDs []uuid.UUID) (string, error) {
	if len(categoryIDs) == 0 {
		return "", nil
	}
	tag := categoryIDs[0].String()[:8]
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("privacy-guardrail-%s-%s-%d", scope.WorkspaceID.String(), tag, time.Now().UTC().UnixNano()),
		TaskQueue: temporalinternal.TaskQueue,
	}, workflows.PrivacyGuardrailSyncWorkflow, workflows.PrivacyGuardrailSyncInput{
		SyncScope:   scope,
		CategoryIDs: categoryIDs,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}
