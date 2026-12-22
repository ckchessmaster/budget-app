package workflows

import (
	"errors"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

func TestBankSyncWorkflow_Unit(t *testing.T) {
	t.Run("executes full pipeline including Plaid items and notification evaluation", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}
		sfData := &simplefin.DataResponse{}
		plaidItemID := uuid.New()

		var acts *activities.BankActivities
		var plaidActs *activities.PlaidActivities
		var stripeActs *activities.StripeActivities
		var privacyActs *activities.PrivacyActivities
		var receiptActs *activities.ReceiptActivities
		env.OnActivity(acts.CheckWorkspaceVisibleActivity, mock.Anything, scope).Return(true, nil).Once()
		env.OnActivity(acts.FetchSimpleFINDataActivity, mock.Anything, scope).Return(sfData, nil).Once()
		env.OnActivity(acts.PersistTransactionsActivity, mock.Anything, activities.PersistTransactionsInput{
			SyncScope: scope,
			Data:      sfData,
		}).Return(activities.PersistTransactionsResult{
			FetchedCount:  4,
			InsertedCount: 3,
			SettledCount:  1,
		}, nil).Once()
		env.OnActivity(plaidActs.ListActivePlaidItemsActivity, mock.Anything, scope).Return([]uuid.UUID{plaidItemID}, nil).Once()
		env.OnActivity(plaidActs.SyncPlaidItemActivity, mock.Anything, activities.SyncPlaidItemInput{
			SyncScope:   scope,
			PlaidItemID: plaidItemID,
		}).Return(activities.PlaidSyncResult{
			FetchedCount: 2,
			AddedCount:   2,
		}, nil).Once()
		env.OnActivity(stripeActs.ListActiveStripeAccountsActivity, mock.Anything, scope).Return([]uuid.UUID(nil), nil).Once()
		env.OnActivity(privacyActs.CheckPrivacyEnabledActivity, mock.Anything, scope).Return(false, nil).Once()
		env.OnActivity(acts.DetectAndLinkTransfersActivity, mock.Anything, scope).Return(1, nil).Once()
		env.OnActivity(acts.NormalizeMerchantsActivity, mock.Anything, scope).Return(3, nil).Once()
		env.OnActivity(acts.ApplyCategorizationRulesActivity, mock.Anything, scope).Return(2, nil).Once()
		env.OnActivity(receiptActs.SignalPendingReceiptsActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(acts.EvaluateNotificationsActivity, mock.Anything, scope).Return(notifications.EvaluationResult{
			SpendingAlertsSent:  1,
			StatementAlertsSent: 1,
		}, nil).Once()

		env.ExecuteWorkflow(BankSyncWorkflow, BankSyncInput{SyncScope: scope})
		if !env.IsWorkflowCompleted() {
			t.Fatal("expected BankSyncWorkflow to complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("unexpected workflow error: %v", err)
		}

		var res BankSyncResult
		if err := env.GetWorkflowResult(&res); err != nil {
			t.Fatalf("failed to decode workflow result: %v", err)
		}
		if res.FetchedCount != 6 || res.InsertedCount != 5 || res.PlaidAddedCount != 2 || res.SettledCount != 1 || res.TransfersLinked != 1 || res.NormalizedCount != 3 || res.AutoCategorizedCount != 2 || res.NotificationsSent != 2 {
			t.Fatalf("unexpected BankSyncResult: %+v", res)
		}
		env.AssertExpectations(t)
	})

	t.Run("notification evaluation failure degrades to warning without failing sync", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}
		sfData := &simplefin.DataResponse{}

		var acts *activities.BankActivities
		var plaidActs *activities.PlaidActivities
		var stripeActs *activities.StripeActivities
		var privacyActs *activities.PrivacyActivities
		var receiptActs *activities.ReceiptActivities
		env.OnActivity(acts.CheckWorkspaceVisibleActivity, mock.Anything, scope).Return(true, nil).Once()
		env.OnActivity(acts.FetchSimpleFINDataActivity, mock.Anything, scope).Return(sfData, nil).Once()
		env.OnActivity(acts.PersistTransactionsActivity, mock.Anything, activities.PersistTransactionsInput{
			SyncScope: scope,
			Data:      sfData,
		}).Return(activities.PersistTransactionsResult{
			FetchedCount:  2,
			InsertedCount: 2,
			Warnings:      []string{"upstream minor warning"},
		}, nil).Once()
		env.OnActivity(plaidActs.ListActivePlaidItemsActivity, mock.Anything, scope).Return([]uuid.UUID(nil), nil).Once()
		env.OnActivity(stripeActs.ListActiveStripeAccountsActivity, mock.Anything, scope).Return([]uuid.UUID(nil), nil).Once()
		env.OnActivity(privacyActs.CheckPrivacyEnabledActivity, mock.Anything, scope).Return(false, nil).Once()
		env.OnActivity(acts.DetectAndLinkTransfersActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(acts.NormalizeMerchantsActivity, mock.Anything, scope).Return(2, nil).Once()
		env.OnActivity(acts.ApplyCategorizationRulesActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(receiptActs.SignalPendingReceiptsActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(acts.EvaluateNotificationsActivity, mock.Anything, scope).Return(notifications.EvaluationResult{}, errors.New("push gateway down")).Times(3)

		env.ExecuteWorkflow(BankSyncWorkflow, BankSyncInput{SyncScope: scope})
		if !env.IsWorkflowCompleted() {
			t.Fatal("expected BankSyncWorkflow to complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("expected non-fatal notification failure, got error: %v", err)
		}

		var res BankSyncResult
		if err := env.GetWorkflowResult(&res); err != nil {
			t.Fatalf("failed to decode workflow result: %v", err)
		}
		if res.NotificationsSent != 0 {
			t.Fatalf("NotificationsSent = %d, want 0", res.NotificationsSent)
		}
		if len(res.Warnings) != 2 || res.Warnings[0] != "upstream minor warning" || res.Warnings[1] != "notification evaluation failed" {
			t.Fatalf("unexpected warnings: %+v", res.Warnings)
		}
		env.AssertExpectations(t)
	})

	t.Run("records sanitized sync failure when FetchSimpleFINDataActivity fails", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}

		var acts *activities.BankActivities
		env.OnActivity(acts.CheckWorkspaceVisibleActivity, mock.Anything, scope).Return(true, nil).Once()
		// No Times() bound: the fetch retry ladder decides how many attempts
		// happen, and this test only asserts the terminal outcome.
		env.OnActivity(acts.FetchSimpleFINDataActivity, mock.Anything, scope).Return((*simplefin.DataResponse)(nil), errors.New("HTTP 403: Access token revoked"))
		env.OnActivity(acts.RecordSyncFailureActivity, mock.Anything, mock.MatchedBy(func(in activities.RecordSyncFailureInput) bool {
			return in.SyncScope == scope && in.ErrorMessage != ""
		})).Return(nil).Once()

		env.ExecuteWorkflow(BankSyncWorkflow, BankSyncInput{SyncScope: scope})
		if !env.IsWorkflowCompleted() {
			t.Fatal("expected BankSyncWorkflow to complete")
		}
		if err := env.GetWorkflowError(); err == nil {
			t.Fatal("expected workflow error on fetch failure")
		}
		env.AssertExpectations(t)
	})

	t.Run("short-circuits cleanly when the workspace is not visible", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}

		// Only the visibility check is mocked: any downstream activity would fail
		// the test environment with an unregistered-activity error, so a clean
		// completion here proves the pipeline was skipped.
		var acts *activities.BankActivities
		env.OnActivity(acts.CheckWorkspaceVisibleActivity, mock.Anything, scope).Return(false, nil).Once()

		env.ExecuteWorkflow(BankSyncWorkflow, BankSyncInput{SyncScope: scope})
		if !env.IsWorkflowCompleted() {
			t.Fatal("expected BankSyncWorkflow to complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("unexpected workflow error: %v", err)
		}

		var res BankSyncResult
		if err := env.GetWorkflowResult(&res); err != nil {
			t.Fatalf("failed to decode workflow result: %v", err)
		}
		if res.FetchedCount != 0 || res.InsertedCount != 0 || len(res.Warnings) != 0 {
			t.Fatalf("expected empty result for invisible workspace, got %+v", res)
		}
		env.AssertNotCalled(t, "RecordSyncFailureActivity")
		env.AssertExpectations(t)
	})

	t.Run("recovers from transient fetch failures without recording a sync failure", func(t *testing.T) {
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()

		scope := temporalinternal.SyncScope{
			WorkspaceID: uuid.New(),
			UserID:      uuid.New(),
		}
		sfData := &simplefin.DataResponse{}
		dnsErr := errors.New("dial tcp: lookup beta-bridge.simplefin.org on 10.96.0.10:53: server misbehaving")

		var acts *activities.BankActivities
		var plaidActs *activities.PlaidActivities
		var stripeActs *activities.StripeActivities
		var privacyActs *activities.PrivacyActivities
		var receiptActs *activities.ReceiptActivities
		env.OnActivity(acts.CheckWorkspaceVisibleActivity, mock.Anything, scope).Return(true, nil).Once()
		// Three transient failures (beyond the old 3-attempt ladder), then success
		// on attempt 4 within the widened 5-attempt policy.
		env.OnActivity(acts.FetchSimpleFINDataActivity, mock.Anything, scope).Return((*simplefin.DataResponse)(nil), dnsErr).Times(3)
		env.OnActivity(acts.FetchSimpleFINDataActivity, mock.Anything, scope).Return(sfData, nil).Once()
		env.OnActivity(acts.PersistTransactionsActivity, mock.Anything, activities.PersistTransactionsInput{
			SyncScope: scope,
			Data:      sfData,
		}).Return(activities.PersistTransactionsResult{FetchedCount: 1, InsertedCount: 1}, nil).Once()
		env.OnActivity(plaidActs.ListActivePlaidItemsActivity, mock.Anything, scope).Return([]uuid.UUID(nil), nil).Once()
		env.OnActivity(stripeActs.ListActiveStripeAccountsActivity, mock.Anything, scope).Return([]uuid.UUID(nil), nil).Once()
		env.OnActivity(privacyActs.CheckPrivacyEnabledActivity, mock.Anything, scope).Return(false, nil).Once()
		env.OnActivity(acts.DetectAndLinkTransfersActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(acts.NormalizeMerchantsActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(acts.ApplyCategorizationRulesActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(receiptActs.SignalPendingReceiptsActivity, mock.Anything, scope).Return(0, nil).Once()
		env.OnActivity(acts.EvaluateNotificationsActivity, mock.Anything, scope).Return(notifications.EvaluationResult{}, nil).Once()

		env.ExecuteWorkflow(BankSyncWorkflow, BankSyncInput{SyncScope: scope})
		if !env.IsWorkflowCompleted() {
			t.Fatal("expected BankSyncWorkflow to complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("unexpected workflow error: %v", err)
		}

		var res BankSyncResult
		if err := env.GetWorkflowResult(&res); err != nil {
			t.Fatalf("failed to decode workflow result: %v", err)
		}
		if res.FetchedCount != 1 || res.InsertedCount != 1 {
			t.Fatalf("unexpected BankSyncResult: %+v", res)
		}
		env.AssertNotCalled(t, "RecordSyncFailureActivity")
		env.AssertExpectations(t)
	})
}
