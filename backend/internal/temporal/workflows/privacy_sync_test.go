package workflows

import (
	"reflect"
	"strings"
	"testing"
	"time"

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

// Fixed UUIDs so the expected sorted order (by string) is known up front.
var (
	debounceCatA = uuid.Must(uuid.Parse("11111111-1111-1111-1111-111111111111"))
	debounceCatB = uuid.Must(uuid.Parse("22222222-2222-2222-2222-222222222222"))
	debounceCatC = uuid.Must(uuid.Parse("33333333-3333-3333-3333-333333333333"))
)

func TestPrivacyGuardrailSyncWorkflowDebouncesAndDedups(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{WorkspaceID: uuid.New(), UserID: uuid.New()}

	var pa *activities.PrivacyActivities
	// Input [C, A] plus signals [B] and [C, B] must coalesce into exactly one
	// activity call carrying the deduped, string-sorted union [A, B, C].
	env.OnActivity(pa.SyncPrivacyCategoryGuardrailsActivity, mock.Anything, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatA, debounceCatB, debounceCatC},
	}).Return(&activities.PrivacyGuardrailSyncResult{CardsUpdated: 2}, nil).Once()

	env.RegisterDelayedCallback(func() {
		// Both signals land inside the 3s debounce window: the first buffers without
		// a workflow task, the second flushes one.
		env.SignalWorkflowSkippingWorkflowTask(GuardrailSyncSignalName, GuardrailSyncSignal{
			CategoryIDs: []uuid.UUID{debounceCatB},
		})
		env.SignalWorkflow(GuardrailSyncSignalName, GuardrailSyncSignal{
			CategoryIDs: []uuid.UUID{debounceCatC, debounceCatB},
		})
	}, 1*time.Second)

	env.ExecuteWorkflow(PrivacyGuardrailSyncWorkflow, PrivacyGuardrailSyncInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatC, debounceCatA},
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res activities.PrivacyGuardrailSyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get result error: %v", err)
	}
	if res.CardsUpdated != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	env.AssertExpectations(t)
}

func TestPrivacyGuardrailSyncWorkflowHoldsDebounceWindowAcrossTasks(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{WorkspaceID: uuid.New(), UserID: uuid.New()}

	var pa *activities.PrivacyActivities
	// Signals arrive in separate workflow tasks at t=1s and t=2s, both inside the
	// 3s window. The activity must NOT run on the first signal: it must wait out
	// the full window and run exactly once with the union [A, B, C]. Under a
	// flush-on-first-signal bug the activity would run early with [A, B] and this
	// expectation would not match.
	env.OnActivity(pa.SyncPrivacyCategoryGuardrailsActivity, mock.Anything, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatA, debounceCatB, debounceCatC},
	}).Return(&activities.PrivacyGuardrailSyncResult{CardsUpdated: 1}, nil).Once()

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(GuardrailSyncSignalName, GuardrailSyncSignal{
			CategoryIDs: []uuid.UUID{debounceCatB},
		})
	}, 1*time.Second)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(GuardrailSyncSignalName, GuardrailSyncSignal{
			CategoryIDs: []uuid.UUID{debounceCatC},
		})
	}, 2*time.Second)

	env.ExecuteWorkflow(PrivacyGuardrailSyncWorkflow, PrivacyGuardrailSyncInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatA},
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res activities.PrivacyGuardrailSyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get result error: %v", err)
	}
	if res.CardsUpdated != 1 {
		t.Fatalf("expected exactly one coalesced sync, got %+v", res)
	}
	env.AssertExpectations(t)
}

func TestPrivacyMonthlyGuardrailWorkflowRejectsMissingScope(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	// Missing UserID must fail without touching any activity.
	env.ExecuteWorkflow(PrivacyMonthlyGuardrailWorkflow, PrivacySyncInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: uuid.New()},
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err == nil {
		t.Fatal("expected error when UserID is missing")
	}

	env2 := suite.NewTestWorkflowEnvironment()
	env2.ExecuteWorkflow(PrivacyMonthlyGuardrailWorkflow, PrivacySyncInput{
		SyncScope: temporalinternal.SyncScope{UserID: uuid.New()},
	})
	if !env2.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env2.GetWorkflowError(); err == nil {
		t.Fatal("expected error when WorkspaceID is missing")
	}

	env.AssertNotCalled(t, "ListGuardrailCategoryIDsActivity", mock.Anything, mock.Anything)
	env2.AssertNotCalled(t, "ListGuardrailCategoryIDsActivity", mock.Anything, mock.Anything)
}

func TestPrivacyMonthlyGuardrailWorkflowSkipsWhenNoCategories(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{WorkspaceID: uuid.New(), UserID: uuid.New()}

	var pa *activities.PrivacyActivities
	env.OnActivity(pa.ListGuardrailCategoryIDsActivity, mock.Anything, scope).
		Return([]uuid.UUID(nil), nil).Once()

	env.ExecuteWorkflow(PrivacyMonthlyGuardrailWorkflow, PrivacySyncInput{SyncScope: scope})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res activities.PrivacyGuardrailSyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get result error: %v", err)
	}
	if res.CardsUpdated != 0 || res.CardsPaused != 0 || res.CardsResumed != 0 {
		t.Fatalf("expected empty result, got %+v", res)
	}
	env.AssertExpectations(t)
	env.AssertNotCalled(t, "SyncPrivacyCategoryGuardrailsActivity", mock.Anything, mock.Anything)
}

func TestPrivacyMonthlyGuardrailWorkflowSyncsDiscoveredCategories(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{WorkspaceID: uuid.New(), UserID: uuid.New()}
	catA := uuid.Must(uuid.Parse("11111111-1111-1111-1111-111111111111"))
	catB := uuid.Must(uuid.Parse("22222222-2222-2222-2222-222222222222"))

	var pa *activities.PrivacyActivities
	env.OnActivity(pa.ListGuardrailCategoryIDsActivity, mock.Anything, scope).
		Return([]uuid.UUID{catA, catB}, nil).Once()
	env.OnActivity(pa.SyncPrivacyCategoryGuardrailsActivity, mock.Anything, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{catA, catB},
	}).Return(&activities.PrivacyGuardrailSyncResult{
		CardsUpdated: 2,
		CardsResumed: 1,
	}, nil).Once()

	env.ExecuteWorkflow(PrivacyMonthlyGuardrailWorkflow, PrivacySyncInput{SyncScope: scope})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res activities.PrivacyGuardrailSyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get result error: %v", err)
	}
	if res.CardsUpdated != 2 || res.CardsResumed != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	env.AssertExpectations(t)
}

func TestPrivacyGuardrailSyncWorkflowRerunsWhenDirtyDuringActivity(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	scope := temporalinternal.SyncScope{WorkspaceID: uuid.New(), UserID: uuid.New()}

	var pa *activities.PrivacyActivities
	// First pass syncs the input category; the activity blocks for 2s on the workflow
	// clock while a guardrail_dirty signal for debounceCatC is delivered mid-flight.
	env.OnActivity(pa.SyncPrivacyCategoryGuardrailsActivity, mock.Anything, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatA},
	}).Return(&activities.PrivacyGuardrailSyncResult{CardsUpdated: 1}, nil).Once().After(2 * time.Second)
	// The post-activity drain must pick the signal up and run a second debounced pass.
	env.OnActivity(pa.SyncPrivacyCategoryGuardrailsActivity, mock.Anything, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatC},
	}).Return(&activities.PrivacyGuardrailSyncResult{CardsUpdated: 1}, nil).Once()

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(GuardrailSyncSignalName, GuardrailSyncSignal{
			CategoryIDs: []uuid.UUID{debounceCatC},
		})
	}, 4*time.Second)

	env.ExecuteWorkflow(PrivacyGuardrailSyncWorkflow, PrivacyGuardrailSyncInput{
		SyncScope:   scope,
		CategoryIDs: []uuid.UUID{debounceCatA},
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("unexpected workflow error: %v", err)
	}
	var res activities.PrivacyGuardrailSyncResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("get result error: %v", err)
	}
	if res.CardsUpdated != 2 {
		t.Fatalf("expected both debounced passes to run, got %+v", res)
	}
	env.AssertExpectations(t)
}
