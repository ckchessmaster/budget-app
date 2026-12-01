package workflows

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

func TestPlaidSyncWorkflowInputCarriesNoCredential(t *testing.T) {
	typ := reflect.TypeOf(PlaidSyncInput{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		name := strings.ToLower(f.Name)
		if strings.Contains(name, "token") || strings.Contains(name, "secret") || strings.Contains(name, "credential") {
			t.Fatalf("PlaidSyncInput must never carry credential field %q", f.Name)
		}
	}
}

func TestPlaidSyncWorkflow_Unit(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	itemID := uuid.New()

	var plaidActs *activities.PlaidActivities
	var bankActs *activities.BankActivities
	var receiptActs *activities.ReceiptActivities

	env.OnActivity(plaidActs.SyncPlaidItemActivity, mock.Anything, activities.SyncPlaidItemInput{
		SyncScope:   scope,
		PlaidItemID: itemID,
	}).Return(activities.PlaidSyncResult{
		FetchedCount:       5,
		AddedCount:         3,
		ModifiedCount:      1,
		RemovedCount:       1,
		SettledCount:       1,
		ManualMatchedCount: 1,
	}, nil).Once()
	env.OnActivity(bankActs.DetectAndLinkTransfersActivity, mock.Anything, scope).Return(2, nil).Once()
	env.OnActivity(bankActs.NormalizeMerchantsActivity, mock.Anything, scope).Return(3, nil).Once()
	env.OnActivity(bankActs.ApplyCategorizationRulesActivity, mock.Anything, scope).Return(1, nil).Once()
	env.OnActivity(receiptActs.SignalPendingReceiptsActivity, mock.Anything, scope).Return(0, nil).Once()
	env.OnActivity(bankActs.EvaluateNotificationsActivity, mock.Anything, scope).Return(notifications.EvaluationResult{}, errors.New("push down")).Times(3)

	env.ExecuteWorkflow(PlaidSyncWorkflow, PlaidSyncInput{
		SyncScope:   scope,
		PlaidItemID: itemID,
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("expected PlaidSyncWorkflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var res PlaidSyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("failed to decode result: %v", err)
	}
	if res.AddedCount != 3 || res.ModifiedCount != 1 || res.RemovedCount != 1 || res.TransfersLinked != 2 || len(res.Warnings) != 1 {
		t.Fatalf("unexpected PlaidSyncResult: %+v", res)
	}
	env.AssertExpectations(t)
}
