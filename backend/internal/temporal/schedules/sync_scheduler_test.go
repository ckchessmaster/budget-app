package schedules

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
)

func TestEnsureWorkspaceSyncSchedule(t *testing.T) {
	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}

	t.Run("treats ErrScheduleAlreadyRunning as idempotent", func(t *testing.T) {
		// The SDK returns this sentinel (not a *serviceerror.AlreadyExists) when
		// the server reports WorkflowExecutionAlreadyStarted for the schedule ID.
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				createFn: func(_ context.Context, _ client.ScheduleOptions) (client.ScheduleHandle, error) {
					return nil, temporal.ErrScheduleAlreadyRunning
				},
			},
		}

		if err := EnsureWorkspaceSyncSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("expected nil on ErrScheduleAlreadyRunning, got %v", err)
		}
	})

	t.Run("treats AlreadyExists as idempotent", func(t *testing.T) {
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				createFn: func(_ context.Context, _ client.ScheduleOptions) (client.ScheduleHandle, error) {
					return nil, serviceerror.NewAlreadyExists("exists")
				},
			},
		}

		if err := EnsureWorkspaceSyncSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("expected nil on AlreadyExists, got %v", err)
		}
	})
}

func TestDeleteWorkspaceSchedules(t *testing.T) {
	wsID := uuid.New()
	expected := []string{
		"bank-sync-" + wsID.String(),
		"month-end-rollover-" + wsID.String(),
		"net-worth-snapshot-" + wsID.String(),
		"privacy-guardrail-monthly-" + wsID.String(),
	}
	sort.Strings(expected)

	t.Run("deletes all workspace schedules and ignores NotFound", func(t *testing.T) {
		var deleted []string
		tc := &stubTemporalClient{
			schedClient: &stubScheduleClient{
				getHandleFn: func(_ context.Context, scheduleID string) client.ScheduleHandle {
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error {
							deleted = append(deleted, scheduleID)
							if scheduleID == "month-end-rollover-"+wsID.String() {
								return serviceerror.NewNotFound("not found")
							}
							return nil
						},
					}
				},
			},
		}

		if err := DeleteWorkspaceSchedules(context.Background(), tc, wsID); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		sort.Strings(deleted)
		if !reflect.DeepEqual(deleted, expected) {
			t.Fatalf("deleted = %v, want %v", deleted, expected)
		}
	})

	t.Run("returns non-NotFound error while still attempting remaining schedules", func(t *testing.T) {
		boom := errors.New("temporal unavailable")
		var attempts int
		tc := &stubTemporalClient{
			schedClient: &stubScheduleClient{
				getHandleFn: func(_ context.Context, scheduleID string) client.ScheduleHandle {
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error {
							attempts++
							if scheduleID == "bank-sync-"+wsID.String() {
								return boom
							}
							return nil
						},
					}
				},
			},
		}

		if err := DeleteWorkspaceSchedules(context.Background(), tc, wsID); !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}
		if attempts != 4 {
			t.Fatalf("attempts = %d, want 4", attempts)
		}
	})
}

func TestEnsureAndDeleteWorkspacePrivacyGuardrailSchedule(t *testing.T) {
	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	wantID := PrivacyMonthlyGuardrailScheduleID(scope.WorkspaceID)
	if wantID != "privacy-guardrail-monthly-"+scope.WorkspaceID.String() {
		t.Fatalf("schedule ID = %q, want privacy-guardrail-monthly-<uuid>", wantID)
	}

	t.Run("creates monthly cron schedule with jitter", func(t *testing.T) {
		var captured client.ScheduleOptions
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				createFn: func(_ context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
					captured = options
					return &stubScheduleHandle{}, nil
				},
			},
		}

		if err := EnsureWorkspacePrivacyGuardrailSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if captured.ID != wantID {
			t.Fatalf("schedule ID = %q, want %q", captured.ID, wantID)
		}
		if len(captured.Spec.CronExpressions) != 1 || captured.Spec.CronExpressions[0] != "0 0 1 * *" {
			t.Fatalf("unexpected cron spec: %+v", captured.Spec)
		}
		if captured.Spec.Jitter != 15*time.Minute {
			t.Fatalf("jitter = %v, want 15m", captured.Spec.Jitter)
		}
		action, ok := captured.Action.(*client.ScheduleWorkflowAction)
		if !ok {
			t.Fatalf("action is not a ScheduleWorkflowAction: %T", captured.Action)
		}
		if action.TaskQueue != temporalinternal.TaskQueue {
			t.Fatalf("task queue = %q, want %q", action.TaskQueue, temporalinternal.TaskQueue)
		}
	})

	t.Run("treats AlreadyExists as idempotent", func(t *testing.T) {
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				createFn: func(_ context.Context, _ client.ScheduleOptions) (client.ScheduleHandle, error) {
					return nil, serviceerror.NewAlreadyExists("exists")
				},
			},
		}

		if err := EnsureWorkspacePrivacyGuardrailSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("expected nil on AlreadyExists, got %v", err)
		}
	})

	t.Run("treats ErrScheduleAlreadyRunning as idempotent", func(t *testing.T) {
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				createFn: func(_ context.Context, _ client.ScheduleOptions) (client.ScheduleHandle, error) {
					return nil, temporal.ErrScheduleAlreadyRunning
				},
			},
		}

		if err := EnsureWorkspacePrivacyGuardrailSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("expected nil on ErrScheduleAlreadyRunning, got %v", err)
		}
	})

	t.Run("propagates unexpected create error", func(t *testing.T) {
		boom := errors.New("temporal down")
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				createFn: func(_ context.Context, _ client.ScheduleOptions) (client.ScheduleHandle, error) {
					return nil, boom
				},
			},
		}

		if err := EnsureWorkspacePrivacyGuardrailSchedule(context.Background(), tc, scope); !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}
	})

	t.Run("deletes schedule and ignores NotFound", func(t *testing.T) {
		var deletedID string
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				getHandleFn: func(_ context.Context, id string) client.ScheduleHandle {
					deletedID = id
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error {
							return serviceerror.NewNotFound("missing")
						},
					}
				},
			},
		}

		if err := DeleteWorkspacePrivacyGuardrailSchedule(context.Background(), tc, scope.WorkspaceID); err != nil {
			t.Fatalf("expected nil on NotFound, got %v", err)
		}
		if deletedID != wantID {
			t.Fatalf("deleted ID = %q, want %q", deletedID, wantID)
		}
	})

	t.Run("propagates unexpected delete error", func(t *testing.T) {
		boom := errors.New("temporal down")
		tc := &stubTemporalClient{
			schedClient: &netWorthStubScheduleClient{
				getHandleFn: func(_ context.Context, _ string) client.ScheduleHandle {
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error {
							return boom
						},
					}
				},
			},
		}

		if err := DeleteWorkspacePrivacyGuardrailSchedule(context.Background(), tc, scope.WorkspaceID); !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}
	})
}
