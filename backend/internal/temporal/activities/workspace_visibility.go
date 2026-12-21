package activities

import (
	"context"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/jackc/pgx/v5"
)

// CheckWorkspaceVisibleActivity reports whether the workspace is still visible to
// the caller under FORCE ROW LEVEL SECURITY. Orphaned per-workspace Temporal
// schedules outlive their workspace when cleanup missed them, and a sync for a
// deleted or demo-hidden workspace would otherwise run its whole activity chain
// matching zero rows. BankSyncWorkflow short-circuits on false rather than
// running eight activities that can do nothing.
func (a *BankActivities) CheckWorkspaceVisibleActivity(ctx context.Context, scope temporalinternal.SyncScope) (bool, error) {
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	var visible bool
	if err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)
		`, scope.WorkspaceID).Scan(&visible)
	}); err != nil {
		return false, err
	}
	return visible, nil
}
