package schedules

import (
	"context"
	"errors"
	"fmt"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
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

// PrivacyMonthlyGuardrailScheduleID returns the deterministic per-workspace ID of the
// monthly privacy guardrail schedule. The ID embeds the workspace ID, preserving the
// workflow-status authorization invariant for any workflow the schedule starts.
func PrivacyMonthlyGuardrailScheduleID(workspaceID uuid.UUID) string {
	return fmt.Sprintf("privacy-guardrail-monthly-%s", workspaceID.String())
}

// EnsureWorkspacePrivacyGuardrailSchedule registers the monthly privacy guardrail cron
// schedule (0 0 1 * * UTC with 15m jitter) for a workspace, running
// PrivacyMonthlyGuardrailWorkflow so app-paused cards are re-evaluated at month rollover
// even when the previous month was closed out early or the next month was pre-initialized.
// The workflow discovers guardrail-enabled categories at execution time, so the schedule
// carries no static category IDs and stays accurate as cards are linked or unlinked.
func EnsureWorkspacePrivacyGuardrailSchedule(ctx context.Context, c client.Client, scope temporalinternal.SyncScope) error {
	if c == nil || scope.WorkspaceID == uuid.Nil || scope.UserID == uuid.Nil {
		return nil
	}
	_, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: PrivacyMonthlyGuardrailScheduleID(scope.WorkspaceID),
		Spec: client.ScheduleSpec{
			CronExpressions: []string{"0 0 1 * *"},
			Jitter:          15 * time.Minute,
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        fmt.Sprintf("privacy-guardrail-monthly-wf-%s", scope.WorkspaceID.String()),
			Workflow:  workflows.PrivacyMonthlyGuardrailWorkflow,
			TaskQueue: temporalinternal.TaskQueue,
			Args:      []any{workflows.PrivacySyncInput{SyncScope: scope}},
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

// DeleteWorkspacePrivacyGuardrailSchedule removes the monthly privacy guardrail schedule
// for a workspace, ignoring NotFound.
func DeleteWorkspacePrivacyGuardrailSchedule(ctx context.Context, c client.Client, workspaceID uuid.UUID) error {
	if c == nil || workspaceID == uuid.Nil {
		return nil
	}
	err := c.ScheduleClient().GetHandle(ctx, PrivacyMonthlyGuardrailScheduleID(workspaceID)).Delete(ctx)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return nil
		}
		return err
	}
	return nil
}

// EnsureMonthlyGuardrailSchedule ensures the workspace's monthly privacy guardrail schedule
// exists (idempotent). Implemented so privacy.Handler can manage the schedule lifecycle
// without importing the schedules package.
func (s PrivacyStarter) EnsureMonthlyGuardrailSchedule(ctx context.Context, scope temporalinternal.SyncScope) error {
	return EnsureWorkspacePrivacyGuardrailSchedule(ctx, s.Client, scope)
}

// DeleteMonthlyGuardrailSchedule removes the workspace's monthly privacy guardrail schedule
// (idempotent, ignores NotFound).
func (s PrivacyStarter) DeleteMonthlyGuardrailSchedule(ctx context.Context, workspaceID uuid.UUID) error {
	return DeleteWorkspacePrivacyGuardrailSchedule(ctx, s.Client, workspaceID)
}
