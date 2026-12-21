package schedules

import (
	"context"
	"errors"
	"fmt"
	"testing"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
)

type netWorthStubScheduleClient struct {
	client.ScheduleClient
	createFn    func(ctx context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error)
	getHandleFn func(ctx context.Context, scheduleID string) client.ScheduleHandle
}

func (s *netWorthStubScheduleClient) Create(ctx context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
	return s.createFn(ctx, options)
}

func (s *netWorthStubScheduleClient) GetHandle(ctx context.Context, scheduleID string) client.ScheduleHandle {
	return s.getHandleFn(ctx, scheduleID)
}

func TestNetWorthSnapshotSchedule(t *testing.T) {
	scope := temporalinternal.SyncScope{
		WorkspaceID: uuid.New(),
		UserID:      uuid.New(),
	}
	wantID := fmt.Sprintf("net-worth-snapshot-%s", scope.WorkspaceID.String())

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

		if err := EnsureWorkspaceNetWorthSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if captured.ID != wantID {
			t.Fatalf("schedule ID = %q, want %q", captured.ID, wantID)
		}
		if len(captured.Spec.CronExpressions) != 1 || captured.Spec.CronExpressions[0] != "0 0 1 * *" {
			t.Fatalf("unexpected cron spec: %+v", captured.Spec)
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

		if err := EnsureWorkspaceNetWorthSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("expected nil on AlreadyExists, got %v", err)
		}
	})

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

		if err := EnsureWorkspaceNetWorthSchedule(context.Background(), tc, scope); err != nil {
			t.Fatalf("expected nil on ErrScheduleAlreadyRunning, got %v", err)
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

		if err := DeleteWorkspaceNetWorthSchedule(context.Background(), tc, scope.WorkspaceID); err != nil {
			t.Fatalf("expected nil on NotFound, got %v", err)
		}
		if deletedID != wantID {
			t.Fatalf("deleted ID = %q, want %q", deletedID, wantID)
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

		if err := EnsureWorkspaceNetWorthSchedule(context.Background(), tc, scope); !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}
	})
}
