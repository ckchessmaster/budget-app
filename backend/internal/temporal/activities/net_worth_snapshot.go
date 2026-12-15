package activities

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/insights"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"go.temporal.io/sdk/temporal"
)

// NetWorthSnapshotActivities implements Temporal activities for capturing monthly net worth snapshots.
type NetWorthSnapshotActivities struct {
	Pool *pgxpool.Pool
}

// CaptureNetWorthSnapshotInput identifies the scoped workspace, acting user, and month to snapshot.
type CaptureNetWorthSnapshotInput struct {
	temporalinternal.SyncScope
	SnapshotMonth time.Time `json:"snapshot_month"`
}

// CaptureNetWorthSnapshotResult summarizes the persisted net worth snapshot.
type CaptureNetWorthSnapshotResult struct {
	WorkspaceID   uuid.UUID       `json:"workspace_id"`
	SnapshotMonth time.Time       `json:"snapshot_month"`
	TotalAssets   decimal.Decimal `json:"total_assets"`
	TotalDebt     decimal.Decimal `json:"total_debt"`
	NetWorth      decimal.Decimal `json:"net_worth"`
	Skipped       bool            `json:"skipped"`
}

// CaptureNetWorthSnapshotActivity computes and idempotently persists a monthly net worth snapshot
// for the target workspace under FORCE ROW LEVEL SECURITY.
func (a *NetWorthSnapshotActivities) CaptureNetWorthSnapshotActivity(
	ctx context.Context,
	input CaptureNetWorthSnapshotInput,
) (*CaptureNetWorthSnapshotResult, error) {
	if a.Pool == nil {
		return nil, temporal.NewNonRetryableApplicationError("database pool is not configured", "NilPoolError", nil)
	}
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError("workspace_id and user_id are required", "InvalidSnapshotInput", nil)
	}
	if input.SnapshotMonth.IsZero() {
		return nil, temporal.NewNonRetryableApplicationError("snapshot_month is required", "InvalidSnapshotInput", nil)
	}

	month := insights.NormalizeSnapshotMonth(input.SnapshotMonth)
	scopedCtx := db.WithWorkspaceID(ctx, input.WorkspaceID)

	var res *CaptureNetWorthSnapshotResult
	err := db.WithWorkspaceTx(scopedCtx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(scopedCtx, `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)`, input.WorkspaceID).Scan(&exists); err != nil {
			return fmt.Errorf("failed to verify workspace existence: %w", err)
		}
		if !exists {
			res = &CaptureNetWorthSnapshotResult{
				WorkspaceID:   input.WorkspaceID,
				SnapshotMonth: month,
				Skipped:       true,
			}
			return nil
		}

		snap, err := insights.CaptureNetWorthSnapshot(scopedCtx, tx, month, time.Now().UTC())
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				res = &CaptureNetWorthSnapshotResult{
					WorkspaceID:   input.WorkspaceID,
					SnapshotMonth: month,
					Skipped:       true,
				}
				return nil
			}
			return err
		}

		res = &CaptureNetWorthSnapshotResult{
			WorkspaceID:   snap.WorkspaceID,
			SnapshotMonth: snap.SnapshotMonth,
			TotalAssets:   snap.TotalAssets,
			TotalDebt:     snap.TotalDebt,
			NetWorth:      snap.NetWorth,
			Skipped:       false,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
