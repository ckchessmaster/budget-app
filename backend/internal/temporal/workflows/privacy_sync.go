package workflows

import (
	"sort"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	// GuardrailSyncSignalName is the signal PrivacyStarter delivers to a running
	// PrivacyGuardrailSyncWorkflow to mark categories dirty; the workflow coalesces
	// signals with its input inside the debounce loop instead of starting a new run.
	GuardrailSyncSignalName = "guardrail_dirty"
	// guardrailDebounceDelay absorbs bursts of GuardrailSyncMiddleware triggers into
	// a single guardrail sync pass.
	guardrailDebounceDelay = 3 * time.Second
)

// GuardrailSyncSignal carries additional dirty category IDs to a running
// PrivacyGuardrailSyncWorkflow. It carries no credentials.
type GuardrailSyncSignal struct {
	CategoryIDs []uuid.UUID `json:"category_ids"`
}

type PrivacySyncInput struct {
	temporalinternal.SyncScope
}

type PrivacyWebhookInput struct {
	temporalinternal.SyncScope
	EventID uuid.UUID `json:"event_id"`
}

type PrivacyGuardrailSyncInput struct {
	temporalinternal.SyncScope
	CategoryIDs []uuid.UUID `json:"category_ids"`
}

type PrivacySyncResult struct {
	CardsSynced        int `json:"cards_synced"`
	TransactionsSynced int `json:"transactions_synced"`
	TransfersMatched   int `json:"transfers_matched"`
	GuardrailsUpdated  int `json:"guardrails_updated,omitempty"`
}

// PrivacySyncWorkflow pulls cards & transactions from Privacy.com and reconciles
// clearing transfers and affected envelope guardrails. Credentials are never passed
// in workflow inputs or results.
func PrivacySyncWorkflow(ctx workflow.Context, input PrivacySyncInput) (*PrivacySyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    3 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var pa *activities.PrivacyActivities
	var syncRes activities.PrivacySyncActivityResult
	if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyWorkspaceActivity, input.SyncScope).Get(ctx, &syncRes); err != nil {
		return nil, err
	}

	out := &PrivacySyncResult{
		CardsSynced:        syncRes.CardsSynced,
		TransactionsSynced: syncRes.TransactionsSynced,
		TransfersMatched:   syncRes.TransfersMatched,
	}

	if len(syncRes.AffectedCategoryIDs) > 0 {
		var gRes activities.PrivacyGuardrailSyncResult
		if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
			SyncScope:   input.SyncScope,
			CategoryIDs: syncRes.AffectedCategoryIDs,
		}).Get(ctx, &gRes); err != nil {
			workflow.GetLogger(ctx).Warn("privacy guardrail sync failed after privacy sync", "error", err)
		} else {
			out.GuardrailsUpdated = gRes.CardsUpdated
		}
	}

	return out, nil
}

// PrivacyWebhookWorkflow idempotently processes a single queued privacy_webhook_events row
// and updates guardrails for any affected category.
func PrivacyWebhookWorkflow(ctx workflow.Context, input PrivacyWebhookInput) (*PrivacySyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 60 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    4,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var pa *activities.PrivacyActivities
	var res activities.PrivacySyncActivityResult
	if err := workflow.ExecuteActivity(ctx, pa.ProcessPrivacyWebhookEventActivity, activities.ProcessPrivacyWebhookInput{
		SyncScope: input.SyncScope,
		EventID:   input.EventID,
	}).Get(ctx, &res); err != nil {
		return nil, err
	}

	out := &PrivacySyncResult{
		CardsSynced:        res.CardsSynced,
		TransactionsSynced: res.TransactionsSynced,
		TransfersMatched:   res.TransfersMatched,
	}

	if len(res.AffectedCategoryIDs) > 0 {
		var gRes activities.PrivacyGuardrailSyncResult
		if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
			SyncScope:   input.SyncScope,
			CategoryIDs: res.AffectedCategoryIDs,
		}).Get(ctx, &gRes); err != nil {
			workflow.GetLogger(ctx).Warn("privacy guardrail sync failed after webhook", "error", err)
		} else {
			out.GuardrailsUpdated = gRes.CardsUpdated
		}
	}

	return out, nil
}

// PrivacyGuardrailSyncWorkflow syncs whole-dollar round-up (ceiling) spend limits and
// auto-pause/resume state for Privacy cards attached to the supplied categories against
// current-month Remaining balance.
//
// Triggers are delivered through SignalWithStartWorkflow with a deterministic per-workspace
// ID, so bursts of GuardrailSyncMiddleware hits coalesce into one run: the workflow debounces
// guardrail_dirty signals for a few seconds, syncs the deduped union of categories once, and
// re-runs while signals keep arriving so no mutation is missed. Version-gated so runs started
// before the debounce rollout replay cleanly on the pre-debounce single-pass body.
func PrivacyGuardrailSyncWorkflow(ctx workflow.Context, input PrivacyGuardrailSyncInput) (*activities.PrivacyGuardrailSyncResult, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 60 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	if workflow.GetVersion(ctx, "guardrail-debounce", workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		// Run started before the debounce rollout: keep the original single pass.
		var pa *activities.PrivacyActivities
		var res activities.PrivacyGuardrailSyncResult
		if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
			SyncScope:   input.SyncScope,
			CategoryIDs: input.CategoryIDs,
		}).Get(ctx, &res); err != nil {
			return nil, err
		}
		return &res, nil
	}

	total := &activities.PrivacyGuardrailSyncResult{}
	pending := make(map[uuid.UUID]struct{}, len(input.CategoryIDs))
	addPending := func(ids []uuid.UUID) {
		for _, id := range ids {
			if id != uuid.Nil {
				pending[id] = struct{}{}
			}
		}
	}
	addPending(input.CategoryIDs)

	dirtyCh := workflow.GetSignalChannel(ctx, GuardrailSyncSignalName)
	var sig GuardrailSyncSignal
	for dirtyCh.ReceiveAsync(&sig) {
		addPending(sig.CategoryIDs)
	}

	for len(pending) > 0 {
		// Debounce: hold the full window open, absorbing every signal that arrives
		// while it is open, and only sync once the timer fires. A signal must not
		// end the window early, or a burst spread across workflow tasks would
		// trigger one sync per signal instead of one coalesced run.
		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		timerFuture := workflow.NewTimer(timerCtx, guardrailDebounceDelay)
		timerFired := false
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(dirtyCh, func(c workflow.ReceiveChannel, _ bool) {
			var s GuardrailSyncSignal
			c.Receive(ctx, &s)
			addPending(s.CategoryIDs)
			for c.ReceiveAsync(&s) {
				addPending(s.CategoryIDs)
			}
		})
		sel.AddFuture(timerFuture, func(workflow.Future) {
			timerFired = true
		})
		for !timerFired {
			sel.Select(ctx)
		}
		cancelTimer()

		// Coalesce anything buffered when the window closed into this pass, so a
		// signal racing the timer event does not force an extra run.
		for dirtyCh.ReceiveAsync(&sig) {
			addPending(sig.CategoryIDs)
		}

		ids := sortedGuardrailCategoryIDs(pending)
		pending = make(map[uuid.UUID]struct{})

		var pa *activities.PrivacyActivities
		var res activities.PrivacyGuardrailSyncResult
		if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
			SyncScope:   input.SyncScope,
			CategoryIDs: ids,
		}).Get(ctx, &res); err != nil {
			return total, err
		}
		total.CardsUpdated += res.CardsUpdated
		total.CardsPaused += res.CardsPaused
		total.CardsResumed += res.CardsResumed

		// Absorb anything that arrived while the activity ran; loop again if so.
		for dirtyCh.ReceiveAsync(&sig) {
			addPending(sig.CategoryIDs)
		}
	}

	return total, nil
}

// PrivacyMonthlyGuardrailWorkflow re-evaluates Privacy card guardrails at the start of
// each calendar month, driven by the per-workspace cron schedule
// privacy-guardrail-monthly-<workspaceID> (0 0 1 * * UTC with 15m jitter). It discovers
// guardrail-enabled categories at execution time via ListGuardrailCategoryIDsActivity,
// so cards linked, unlinked, or closed after the schedule was created are always handled
// accurately. Cards the app paused (paused_by_app) resume automatically once the current
// UTC month's Remaining balance is positive; manual pauses are never touched and
// spend_limit is never sent when Remaining <= $0.00.
func PrivacyMonthlyGuardrailWorkflow(ctx workflow.Context, input PrivacySyncInput) (*activities.PrivacyGuardrailSyncResult, error) {
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError("workspace_id and user_id are required", "InvalidGuardrailScope", nil)
	}

	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 60 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    2 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var pa *activities.PrivacyActivities
	var catIDs []uuid.UUID
	if err := workflow.ExecuteActivity(ctx, pa.ListGuardrailCategoryIDsActivity, input.SyncScope).Get(ctx, &catIDs); err != nil {
		return nil, err
	}
	if len(catIDs) == 0 {
		return &activities.PrivacyGuardrailSyncResult{}, nil
	}

	var res activities.PrivacyGuardrailSyncResult
	if err := workflow.ExecuteActivity(ctx, pa.SyncPrivacyCategoryGuardrailsActivity, activities.SyncPrivacyGuardrailsInput{
		SyncScope:   input.SyncScope,
		CategoryIDs: catIDs,
	}).Get(ctx, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// sortedGuardrailCategoryIDs returns the pending category IDs sorted by their string
// representation so activity inputs are deterministic across replays.
func sortedGuardrailCategoryIDs(pending map[uuid.UUID]struct{}) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}
