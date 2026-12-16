package schedules

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

func TestDeleteWorkspaceSchedules(t *testing.T) {
	wsID := uuid.New()
	expected := []string{
		"bank-sync-" + wsID.String(),
		"month-end-rollover-" + wsID.String(),
		"net-worth-snapshot-" + wsID.String(),
	}
	sort.Strings(expected)

	t.Run("deletes all three workspace schedules and ignores NotFound", func(t *testing.T) {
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
		if attempts != 3 {
			t.Fatalf("attempts = %d, want 3", attempts)
		}
	})
}
