package schedules

import (
	"context"
	"errors"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

type ReceiptReconcileStarter struct {
	Client client.Client
}

func (s ReceiptReconcileStarter) StartReconcile(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) (string, error) {
	if s.Client == nil {
		return "", nil
	}
	wfID := temporalinternal.ReceiptReconcileWorkflowID(scope.WorkspaceID, receiptID)
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                    wfID,
		TaskQueue:             temporalinternal.TaskQueue,
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY,
	}, workflows.ReceiptReconcileWorkflow, workflows.ReceiptReconcileInput{
		SyncScope: scope,
		ReceiptID: receiptID,
	})
	if err != nil {
		var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &alreadyStarted) {
			return wfID, nil
		}
		return "", err
	}
	return run.GetID(), nil
}

func (s ReceiptReconcileStarter) StartReparse(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) (string, error) {
	if s.Client == nil {
		return "", nil
	}
	// Timestamped ID: every Re-run Parser click is new work, and it must not
	// collide with a reconcile workflow already running for the receipt. The ID
	// still embeds workspaceID so status reads satisfy workspace authorization.
	wfID := temporalinternal.ReceiptReparseWorkflowID(scope.WorkspaceID, receiptID, time.Now().UnixNano())
	run, err := s.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                    wfID,
		TaskQueue:             temporalinternal.TaskQueue,
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY,
	}, workflows.ReceiptReparseWorkflow, workflows.ReceiptReconcileInput{
		SyncScope: scope,
		ReceiptID: receiptID,
	})
	if err != nil {
		var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &alreadyStarted) {
			return wfID, nil
		}
		return "", err
	}
	return run.GetID(), nil
}

func (s ReceiptReconcileStarter) SignalResolved(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) error {
	if s.Client == nil {
		return nil
	}
	wfID := temporalinternal.ReceiptReconcileWorkflowID(scope.WorkspaceID, receiptID)
	err := s.Client.SignalWorkflow(ctx, wfID, "", temporalinternal.SignalReceiptResolved, nil)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return nil
		}
	}
	return err
}

func (s ReceiptReconcileStarter) SignalTransactionsSynced(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) error {
	if s.Client == nil {
		return nil
	}
	wfID := temporalinternal.ReceiptReconcileWorkflowID(scope.WorkspaceID, receiptID)
	err := s.Client.SignalWorkflow(ctx, wfID, "", temporalinternal.SignalTransactionsSynced, nil)
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return nil
		}
	}
	return err
}
