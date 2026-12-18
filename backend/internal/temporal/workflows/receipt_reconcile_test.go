package workflows

import (
	"testing"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

func TestReceiptReconcileWorkflow_OrphansAfterSevenDays(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	receiptID := uuid.New()
	actInput := activities.ReceiptActivityInput{SyncScope: scope, ReceiptID: receiptID}

	var acts *activities.ReceiptActivities
	env.OnActivity(acts.ParseReceiptActivity, mock.Anything, actInput).Return(nil).Once()
	env.OnActivity(acts.TryMatchReceiptActivity, mock.Anything, actInput).Return(&activities.TryMatchReceiptResult{
		Matched: false,
		Status:  "UNMATCHED",
	}, nil)
	env.OnActivity(acts.MarkReceiptOrphanedActivity, mock.Anything, actInput).Return(nil).Once()

	env.ExecuteWorkflow(ReceiptReconcileWorkflow, ReceiptReconcileInput{
		SyncScope: scope,
		ReceiptID: receiptID,
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete after 7-day timeout")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}

	var res ReceiptReconcileResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.Status != "ORPHANED" || !res.Orphaned {
		t.Fatalf("expected ORPHANED result, got %+v", res)
	}
	env.AssertExpectations(t)
}

func TestReceiptReconcileWorkflow_MatchesOnTransactionsSyncedSignal(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	receiptID := uuid.New()
	tx1 := uuid.New()
	tx2 := uuid.New()
	actInput := activities.ReceiptActivityInput{SyncScope: scope, ReceiptID: receiptID}

	var acts *activities.ReceiptActivities
	env.OnActivity(acts.ParseReceiptActivity, mock.Anything, actInput).Return(nil).Once()
	env.OnActivity(acts.TryMatchReceiptActivity, mock.Anything, actInput).Return(&activities.TryMatchReceiptResult{
		Matched: false,
		Status:  "UNMATCHED",
	}, nil).Once()
	env.OnActivity(acts.TryMatchReceiptActivity, mock.Anything, actInput).Return(&activities.TryMatchReceiptResult{
		Matched:             true,
		Status:              "MATCHED_MULTI",
		MatchedTransactions: []uuid.UUID{tx1, tx2},
	}, nil).Once()

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(temporalinternal.SignalTransactionsSynced, nil)
	}, 2*time.Hour)

	env.ExecuteWorkflow(ReceiptReconcileWorkflow, ReceiptReconcileInput{
		SyncScope: scope,
		ReceiptID: receiptID,
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var res ReceiptReconcileResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.Status != "MATCHED_MULTI" || len(res.MatchedTransactions) != 2 {
		t.Fatalf("expected MATCHED_MULTI with 2 txns, got %+v", res)
	}
	env.AssertExpectations(t)
}

func TestReceiptReconcileWorkflow_ExitsOnResolvedSignal(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	receiptID := uuid.New()
	actInput := activities.ReceiptActivityInput{SyncScope: scope, ReceiptID: receiptID}

	var acts *activities.ReceiptActivities
	env.OnActivity(acts.ParseReceiptActivity, mock.Anything, actInput).Return(nil).Once()
	env.OnActivity(acts.TryMatchReceiptActivity, mock.Anything, actInput).Return(&activities.TryMatchReceiptResult{
		Matched: false,
		Status:  "UNMATCHED",
	}, nil).Once()

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(temporalinternal.SignalReceiptResolved, nil)
	}, 1*time.Hour)

	env.ExecuteWorkflow(ReceiptReconcileWorkflow, ReceiptReconcileInput{
		SyncScope: scope,
		ReceiptID: receiptID,
	})
	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("expected clean completion on resolved signal, err=%v", env.GetWorkflowError())
	}
	var res ReceiptReconcileResult
	_ = env.GetWorkflowResult(&res)
	if res.Status != "RESOLVED" {
		t.Fatalf("expected RESOLVED, got %+v", res)
	}
	env.AssertExpectations(t)
}

func TestReceiptReparseWorkflow_ReparsesAndMatches(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	receiptID := uuid.New()
	txID := uuid.New()
	actInput := activities.ReceiptActivityInput{
		SyncScope:    scope,
		ReceiptID:    receiptID,
		ForceReparse: true,
	}

	var acts *activities.ReceiptActivities
	env.OnActivity(acts.ParseReceiptActivity, mock.Anything, actInput).Return(nil).Once()
	env.OnActivity(acts.TryMatchReceiptActivity, mock.Anything, actInput).Return(&activities.TryMatchReceiptResult{
		Matched:             true,
		Status:              "MATCHED_SINGLE",
		MatchedTransactions: []uuid.UUID{txID},
	}, nil).Once()

	env.ExecuteWorkflow(ReceiptReparseWorkflow, ReceiptReconcileInput{
		SyncScope: scope,
		ReceiptID: receiptID,
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res ReceiptReconcileResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.Status != "MATCHED_SINGLE" || len(res.MatchedTransactions) != 1 || res.MatchedTransactions[0] != txID {
		t.Fatalf("expected MATCHED_SINGLE with txID, got %+v", res)
	}
	env.AssertExpectations(t)
}
