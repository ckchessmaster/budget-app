package workflows

import (
	"reflect"
	"strings"
	"testing"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

func TestPrivacyWorkflowInputsCarryNoCredential(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeOf(PrivacySyncInput{}),
		reflect.TypeOf(PrivacyWebhookInput{}),
		reflect.TypeOf(PrivacyGuardrailSyncInput{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name)
			if strings.Contains(name, "key") || strings.Contains(name, "secret") || strings.Contains(name, "token") {
				t.Fatalf("workflow input %s must not carry credential field %s", typ.Name(), typ.Field(i).Name)
			}
		}
	}
}

func TestPrivacySyncWorkflowTriggersGuardrails(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	wsID := uuid.New()
	userID := uuid.New()
	catID := uuid.New()
	scope := temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}

	var pa *activities.PrivacyActivities
	env.OnActivity(pa.SyncPrivacyWorkspaceActivity, mock.Anything, scope).Return(&activities.PrivacySyncActivityResult{
		CardsSynced:         2,
		TransactionsSynced:  3,
		TransfersMatched:    1,
		AffectedCategoryIDs: []uuid.UUID{catID},
	}, nil)
	env.OnActivity(pa.SyncPrivacyCategoryGuardrailsActivity, mock.Anything, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{catID},
	}).Return(&activities.PrivacyGuardrailSyncResult{
		CardsUpdated: 1,
		CardsPaused:  1,
	}, nil)

	env.ExecuteWorkflow(PrivacySyncWorkflow, PrivacySyncInput{SyncScope: scope})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res PrivacySyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get result error: %v", err)
	}
	if res.CardsSynced != 2 || res.TransactionsSynced != 3 || res.TransfersMatched != 1 || res.GuardrailsUpdated != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestPrivacyWebhookWorkflow(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	wsID := uuid.New()
	userID := uuid.New()
	eventID := uuid.New()
	scope := temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}

	var pa *activities.PrivacyActivities
	env.OnActivity(pa.ProcessPrivacyWebhookEventActivity, mock.Anything, activities.ProcessPrivacyWebhookInput{
		SyncScope: scope,
		EventID:   eventID,
	}).Return(&activities.PrivacySyncActivityResult{
		TransactionsSynced: 1,
	}, nil)

	env.ExecuteWorkflow(PrivacyWebhookWorkflow, PrivacyWebhookInput{
		SyncScope: scope,
		EventID:   eventID,
	})
	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("webhook workflow failed: %v", env.GetWorkflowError())
	}
}
