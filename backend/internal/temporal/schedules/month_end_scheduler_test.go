package schedules

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

type stubScheduleHandle struct {
	client.ScheduleHandle
	deleteFn func(ctx context.Context) error
}

func (h *stubScheduleHandle) Delete(ctx context.Context) error {
	return h.deleteFn(ctx)
}

type stubScheduleClient struct {
	client.ScheduleClient
	getHandleFn func(ctx context.Context, scheduleID string) client.ScheduleHandle
}

func (s *stubScheduleClient) GetHandle(ctx context.Context, scheduleID string) client.ScheduleHandle {
	return s.getHandleFn(ctx, scheduleID)
}

type stubTemporalClient struct {
	client.Client
	schedClient client.ScheduleClient
}

func (c *stubTemporalClient) ScheduleClient() client.ScheduleClient {
	return c.schedClient
}

func TestDeleteWorkspaceRolloverSchedule(t *testing.T) {
	wsID := uuid.New()
	wantID := fmt.Sprintf("month-end-rollover-%s", wsID.String())

	t.Run("deletes legacy schedule cleanly", func(t *testing.T) {
		var capturedID string
		tc := &stubTemporalClient{
			schedClient: &stubScheduleClient{
				getHandleFn: func(_ context.Context, scheduleID string) client.ScheduleHandle {
					capturedID = scheduleID
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error { return nil },
					}
				},
			},
		}

		if err := DeleteWorkspaceRolloverSchedule(context.Background(), tc, wsID); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if capturedID != wantID {
			t.Fatalf("schedule ID = %q, want %q", capturedID, wantID)
		}
	})

	t.Run("ignores NotFound", func(t *testing.T) {
		tc := &stubTemporalClient{
			schedClient: &stubScheduleClient{
				getHandleFn: func(_ context.Context, _ string) client.ScheduleHandle {
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error {
							return serviceerror.NewNotFound("not found")
						},
					}
				},
			},
		}

		if err := DeleteWorkspaceRolloverSchedule(context.Background(), tc, wsID); err != nil {
			t.Fatalf("expected nil on NotFound, got %v", err)
		}
	})

	t.Run("propagates other errors", func(t *testing.T) {
		boom := errors.New("temporal unavailable")
		tc := &stubTemporalClient{
			schedClient: &stubScheduleClient{
				getHandleFn: func(_ context.Context, _ string) client.ScheduleHandle {
					return &stubScheduleHandle{
						deleteFn: func(_ context.Context) error { return boom },
					}
				},
			},
		}

		if err := DeleteWorkspaceRolloverSchedule(context.Background(), tc, wsID); !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}
	})

	t.Run("validates manual trigger scope", func(t *testing.T) {
		tc := &stubTemporalClient{}
		if _, err := TriggerMonthEndRolloverNow(context.Background(), tc, temporalinternal.SyncScope{WorkspaceID: wsID}, time.Now()); err == nil {
			t.Fatalf("expected error when UserID is missing")
		}
		if _, err := TriggerMonthEndRolloverNow(context.Background(), tc, temporalinternal.SyncScope{UserID: uuid.New()}, time.Now()); err == nil {
			t.Fatalf("expected error when WorkspaceID is missing")
		}
	})
}
