package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
)

func TestWithWorkspaceTx(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool, err := pgxpool.New(ctx, getAdminDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect admin: %v", err)
	}
	defer adminPool.Close()

	appPool, err := pgxpool.New(ctx, getTestDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect app: %v", err)
	}
	defer appPool.Close()

	userID := uuid.New()
	workspaceID := uuid.New()

	// Setup workspace and member using admin pool
	if _, err = adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Tx Test Workspace')", workspaceID); err != nil {
		t.Fatalf("failed to create test workspace: %v", err)
	}
	if _, err = adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", workspaceID, userID); err != nil {
		t.Fatalf("failed to create test workspace member: %v", err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", workspaceID)
	}()

	categoryID := uuid.New()

	// 1. Rollback on returned error
	expectedErr := errors.New("simulated error to trigger rollback")
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget, rollover_mode)
			VALUES ($1, $2, 'Temporary Category', 'Test', 50.00, 'SWEEP')
		`, categoryID, workspaceID)
		if execErr != nil {
			return execErr
		}
		return expectedErr
	})

	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}

	// Verify category does not exist in database
	var count int
	err = adminPool.QueryRow(ctx, "SELECT COUNT(*) FROM categories WHERE id = $1", categoryID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to verify category absence: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected category to be rolled back, but found in database")
	}

	// 2. Commit on success
	commitCategoryID := uuid.New()
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget, rollover_mode)
			VALUES ($1, $2, 'Committed Category', 'Test', 75.00, 'SWEEP')
		`, commitCategoryID, workspaceID)
		return execErr
	})
	if err != nil {
		t.Fatalf("expected commit to succeed, got %v", err)
	}

	err = adminPool.QueryRow(ctx, "SELECT COUNT(*) FROM categories WHERE id = $1", commitCategoryID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to query committed category: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 category record committed, got %d", count)
	}
}

// TestWithWorkspaceIDClearsVerifiedMarkerOnOverride is a pure context test (no database):
// switching the active workspace to a different ID must invalidate the verified marker so
// ActiveWorkspaceID cannot short-circuit on a workspace the transaction is not scoped to.
func TestWithWorkspaceIDClearsVerifiedMarkerOnOverride(t *testing.T) {
	wsA := uuid.New()
	wsB := uuid.New()

	// Same ID re-attached: the marker survives.
	ctx := db.WithVerifiedWorkspaceID(db.WithWorkspaceID(context.Background(), wsA), wsA)
	if got, ok := db.VerifiedWorkspaceIDFromContext(ctx); !ok || got != wsA {
		t.Fatalf("marker lost on same-ID WithWorkspaceID: got %s (ok=%v), want %s", got, ok, wsA)
	}
	if got, ok := db.WorkspaceIDFromContext(ctx); !ok || got != wsA {
		t.Fatalf("WorkspaceIDFromContext = %s (ok=%v), want %s", got, ok, wsA)
	}

	// Different ID: the marker is cleared.
	ctx = db.WithWorkspaceID(ctx, wsB)
	if got, ok := db.VerifiedWorkspaceIDFromContext(ctx); ok {
		t.Fatalf("verified marker %s survived an override to %s", got, wsB)
	}
	if got, ok := db.WorkspaceIDFromContext(ctx); !ok || got != wsB {
		t.Fatalf("WorkspaceIDFromContext = %s (ok=%v), want %s", got, ok, wsB)
	}

	// Re-verifying the new workspace re-arms the marker, and a further override
	// clears it again.
	ctx = db.WithVerifiedWorkspaceID(ctx, wsB)
	if got, ok := db.VerifiedWorkspaceIDFromContext(ctx); !ok || got != wsB {
		t.Fatalf("marker not re-armed for %s: got %s (ok=%v)", wsB, got, ok)
	}
	ctx = db.WithWorkspaceID(ctx, wsA)
	if got, ok := db.VerifiedWorkspaceIDFromContext(ctx); ok {
		t.Fatalf("verified marker %s survived a second override to %s", got, wsA)
	}
}

// TestActiveWorkspaceIDVerifiedMarkerIgnoredOnOverride proves the consumer-side guard:
// even if ctx carries a verified marker for workspace A, a subsequent
// WithWorkspaceID(ctx, B) scopes the transaction to B, and ActiveWorkspaceID must
// resolve B (not short-circuit on A).
func TestActiveWorkspaceIDVerifiedMarkerIgnoredOnOverride(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool, err := pgxpool.New(ctx, getAdminDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect admin: %v", err)
	}
	defer adminPool.Close()

	appPool, err := pgxpool.New(ctx, getTestDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect app: %v", err)
	}
	defer appPool.Close()

	userID := uuid.New()
	wsA := uuid.New()
	wsB := uuid.New()

	if _, err = adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Override A'), ($2, 'Override B')", wsA, wsB); err != nil {
		t.Fatalf("failed to create test workspaces: %v", err)
	}
	if _, err = adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner'), ($3, $2, 'owner')", wsA, userID, wsB); err != nil {
		t.Fatalf("failed to create test members: %v", err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id IN ($1, $2)", wsA, wsB)
	}()

	// Marker certified for wsA, then the active workspace is overridden to wsB.
	// WithWorkspaceID clears the stale marker; ActiveWorkspaceID must resolve wsB.
	baseCtx := db.WithVerifiedWorkspaceID(db.WithWorkspaceID(ctx, wsA), wsA)
	overrideCtx := db.WithWorkspaceID(baseCtx, wsB)
	if _, ok := db.VerifiedWorkspaceIDFromContext(overrideCtx); ok {
		t.Fatal("verified marker for wsA survived the override to wsB")
	}

	err = db.WithWorkspaceTx(overrideCtx, appPool, userID, func(tx pgx.Tx) error {
		got, aErr := db.ActiveWorkspaceID(overrideCtx, tx)
		if aErr != nil {
			return aErr
		}
		if got != wsB {
			t.Errorf("ActiveWorkspaceID = %s, want %s (the overridden workspace, not the stale verified marker)", got, wsB)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("override probe transaction failed: %v", err)
	}
}

// TestActiveWorkspaceIDVerifiedMarker pins the contract of the RequireWorkspace fast path:
// a workspace marked with WithVerifiedWorkspaceID resolves with zero verification queries,
// even when the live verification query would reject it. The demo-mode mismatch fixture
// makes the two paths observably different: workspaces.is_demo = FALSE while the user's
// demo_mode_enabled = TRUE, so the unverified query finds no matching workspace and errors,
// while the marker returns the workspace the middleware already checked.
func TestActiveWorkspaceIDVerifiedMarker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool, err := pgxpool.New(ctx, getAdminDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect admin: %v", err)
	}
	defer adminPool.Close()

	appPool, err := pgxpool.New(ctx, getTestDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect app: %v", err)
	}
	defer appPool.Close()

	userID := uuid.New()
	workspaceID := uuid.New()

	if _, err = adminPool.Exec(ctx, "INSERT INTO workspaces (id, name, is_demo) VALUES ($1, 'Verified Marker Workspace', FALSE)", workspaceID); err != nil {
		t.Fatalf("failed to create test workspace: %v", err)
	}
	if _, err = adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", workspaceID, userID); err != nil {
		t.Fatalf("failed to create test member: %v", err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", workspaceID)
	}()

	// Demo preference that contradicts workspaces.is_demo so only the marker path resolves.
	if _, err = adminPool.Exec(ctx, `
		INSERT INTO user_preferences (user_id, demo_mode_enabled) VALUES ($1, TRUE)
		ON CONFLICT (user_id) DO UPDATE SET demo_mode_enabled = TRUE
	`, userID); err != nil {
		t.Fatalf("failed to seed user_preferences: %v", err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM user_preferences WHERE user_id = $1", userID)
	}()

	// Unverified: the verification query rejects the demo mismatch and the fallback
	// finds no workspace matching demo_mode_enabled = TRUE, so resolution must fail.
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		unverifiedCtx := db.WithWorkspaceID(ctx, workspaceID)
		if got, aErr := db.ActiveWorkspaceID(unverifiedCtx, tx); aErr == nil {
			t.Errorf("expected ActiveWorkspaceID to fail without the verified marker on a demo mismatch, got %s", got)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("unverified probe transaction failed: %v", err)
	}

	// Verified: the marker short-circuits the verification query and returns the
	// workspace the middleware already checked against PostgreSQL.
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		verifiedCtx := db.WithVerifiedWorkspaceID(db.WithWorkspaceID(ctx, workspaceID), workspaceID)
		got, aErr := db.ActiveWorkspaceID(verifiedCtx, tx)
		if aErr != nil {
			t.Errorf("expected ActiveWorkspaceID to honor the verified marker: %v", aErr)
			return nil
		}
		if got != workspaceID {
			t.Errorf("ActiveWorkspaceID = %s, want %s", got, workspaceID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verified probe transaction failed: %v", err)
	}
}

func TestWithWorkspaceTx_RollbackOnPanic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool, err := pgxpool.New(ctx, getAdminDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect admin: %v", err)
	}
	defer adminPool.Close()

	appPool, err := pgxpool.New(ctx, getTestDatabaseURL())
	if err != nil {
		t.Fatalf("failed to connect app: %v", err)
	}
	defer appPool.Close()

	userID := uuid.New()
	workspaceID := uuid.New()

	if _, err = adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Panic Test Workspace')", workspaceID); err != nil {
		t.Fatalf("failed to create test workspace: %v", err)
	}
	if _, err = adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", workspaceID, userID); err != nil {
		t.Fatalf("failed to create test member: %v", err)
	}
	defer func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", workspaceID)
	}()

	panicCategoryID := uuid.New()

	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic to propagate")
		}

		var count int
		_ = adminPool.QueryRow(context.Background(), "SELECT COUNT(*) FROM categories WHERE id = $1", panicCategoryID).Scan(&count)
		if count != 0 {
			t.Fatalf("expected category to be rolled back on panic, but found %d records", count)
		}
	}()

	_ = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget, rollover_mode)
			VALUES ($1, $2, 'Panic Category', 'Test', 25.00, 'SWEEP')
		`, panicCategoryID, workspaceID)
		if execErr != nil {
			return execErr
		}
		panic("panic inside tx")
	})
}
