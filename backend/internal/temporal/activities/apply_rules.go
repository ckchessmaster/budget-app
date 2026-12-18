package activities

import (
	"context"
	"log/slog"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/jackc/pgx/v5"
)

// ApplyCategorizationRulesActivity runs priority-ordered workspace categorization rules
// against uncategorized, non-transfer, non-split parent transactions on budget accounts.
//
// A workspace that the caller can no longer see — deleted, or a demo sandbox hidden by a
// demo-mode toggle — exits cleanly instead of erroring. Orphaned per-workspace schedules
// outlive their workspace when cleanup missed them, and the recurring failure they
// produced (three retried ERROR lines every six hours for a workspace that will never
// come back) buried real sync failures in the worker log.
func (a *BankActivities) ApplyCategorizationRulesActivity(ctx context.Context, scope temporalinternal.SyncScope) (int, error) {
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	applied := 0
	err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		var visible bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)
		`, scope.WorkspaceID).Scan(&visible); err != nil {
			return err
		}
		if !visible {
			slog.Warn("workspace not visible; skipping categorization rules",
				"workspace_id", scope.WorkspaceID, "user_id", scope.UserID)
			return nil
		}

		var rErr error
		applied, rErr = categorization.ApplyRulesToWorkspace(ctx, tx, scope.WorkspaceID)
		return rErr
	})
	return applied, err
}
