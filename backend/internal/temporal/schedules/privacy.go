package schedules

import (
	"context"
	"fmt"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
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

// StartGuardrailSync delivers a guardrail_dirty signal to the workspace's deterministic
// guardrail workflow (privacy-guardrail-<workspaceID>), starting it when none is running.
// SignalWithStartWorkflow coalesces bursts of GuardrailSyncMiddleware triggers into a single
// debounced run instead of starting a timestamped workflow per mutation. The ID still embeds
// the workspace ID, preserving the workflow-status authorization invariant.
func (s PrivacyStarter) StartGuardrailSync(ctx context.Context, scope temporalinternal.SyncScope, categoryIDs []uuid.UUID) (string, error) {
	if len(categoryIDs) == 0 {
		return "", nil
	}
	wfID := fmt.Sprintf("privacy-guardrail-%s", scope.WorkspaceID.String())
	run, err := s.Client.SignalWithStartWorkflow(ctx, wfID, workflows.GuardrailSyncSignalName, workflows.GuardrailSyncSignal{
		CategoryIDs: categoryIDs,
	}, client.StartWorkflowOptions{
		TaskQueue: temporalinternal.TaskQueue,
		// A completed or failed run with this ID must never block a future trigger.
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE,
	}, workflows.PrivacyGuardrailSyncWorkflow, workflows.PrivacyGuardrailSyncInput{
		SyncScope:   scope,
		CategoryIDs: categoryIDs,
	})
	if err != nil {
		return "", err
	}
	return run.GetID(), nil
}
