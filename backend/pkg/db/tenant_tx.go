package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type TxFunc func(tx pgx.Tx) error

type workspaceIDContextKey struct{}
type verifiedWorkspaceIDContextKey struct{}
type userEmailContextKey struct{}

// WithWorkspaceID attaches an active workspace ID to ctx so BeginWorkspaceTx /
// WithWorkspaceTx automatically inject app.current_workspace_id into PostgreSQL.
//
// The verified marker certifies one specific workspace. Switching the active
// workspace to a different ID invalidates that certification: the marker is
// cleared (VerifiedWorkspaceIDFromContext treats Nil as unset) so
// ActiveWorkspaceID re-verifies the new workspace instead of short-circuiting
// on the old one.
func WithWorkspaceID(ctx context.Context, workspaceID uuid.UUID) context.Context {
	if workspaceID == uuid.Nil {
		return ctx
	}
	ctx = context.WithValue(ctx, workspaceIDContextKey{}, workspaceID)
	if v, ok := VerifiedWorkspaceIDFromContext(ctx); ok && v != workspaceID {
		ctx = context.WithValue(ctx, verifiedWorkspaceIDContextKey{}, uuid.Nil)
	}
	return ctx
}

// WorkspaceIDFromContext returns the active workspace ID attached by WithWorkspaceID, if any.
func WorkspaceIDFromContext(ctx context.Context) (uuid.UUID, bool) {
	if ctx == nil {
		return uuid.Nil, false
	}
	val, ok := ctx.Value(workspaceIDContextKey{}).(uuid.UUID)
	if !ok || val == uuid.Nil {
		return uuid.Nil, false
	}
	return val, true
}

// WithVerifiedWorkspaceID marks a workspace ID as already verified against PostgreSQL for
// the current request: active membership in workspace_members and the is_demo /
// user_preferences.demo_mode_enabled match. It is set only by the RequireWorkspace
// middleware after a successful lookup transaction, never by Temporal workers or ad hoc
// callers. ActiveWorkspaceID short-circuits on this marker so a request-scoped handler
// does not re-run the verification query inside every transaction it opens; unverified
// callers still execute the full SQL verification.
func WithVerifiedWorkspaceID(ctx context.Context, workspaceID uuid.UUID) context.Context {
	if workspaceID == uuid.Nil {
		return ctx
	}
	return context.WithValue(ctx, verifiedWorkspaceIDContextKey{}, workspaceID)
}

// VerifiedWorkspaceIDFromContext returns the workspace ID attached by WithVerifiedWorkspaceID, if any.
func VerifiedWorkspaceIDFromContext(ctx context.Context) (uuid.UUID, bool) {
	if ctx == nil {
		return uuid.Nil, false
	}
	val, ok := ctx.Value(verifiedWorkspaceIDContextKey{}).(uuid.UUID)
	if !ok || val == uuid.Nil {
		return uuid.Nil, false
	}
	return val, true
}

// WithUserEmail attaches the authenticated user's email to ctx.
func WithUserEmail(ctx context.Context, email string) context.Context {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, userEmailContextKey{}, trimmed)
}

// UserEmailFromContext returns the authenticated user's email attached by WithUserEmail, if any.
func UserEmailFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(userEmailContextKey{}).(string)
	return strings.TrimSpace(val)
}

// BeginWorkspaceTx starts a transaction scoped with Row-Level Security by injecting the
// authenticated user's ID into app.current_user_id and, when present on ctx, the active
// workspace ID into app.current_workspace_id.
//
// Callers that manage commit and rollback by hand must use this instead of pool.Begin.
// Tenant tables carry FORCE ROW LEVEL SECURITY, so an unscoped transaction sees no tenant
// rows at all and every write is rejected by the policies' WITH CHECK clauses, which
// surface as "new row violates row-level security policy" rather than as an auth error.
//
// The caller owns the returned transaction and must commit or roll it back.
func BeginWorkspaceTx(ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID) (pgx.Tx, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}

	// Inject RLS context parameters for tenant isolation (transaction-local).
	// Both set_config calls run in one round-trip when a workspace is present.
	if wsID, ok := WorkspaceIDFromContext(ctx); ok {
		if _, err := tx.Exec(ctx,
			"SELECT set_config('app.current_user_id', $1, true), set_config('app.current_workspace_id', $2, true)",
			userID.String(), wsID.String(),
		); err != nil {
			_ = tx.Rollback(ctx)
			return nil, fmt.Errorf("failed to set RLS context for user %s / workspace %s: %w", userID, wsID, err)
		}
	} else {
		if _, err := tx.Exec(ctx,
			"SELECT set_config('app.current_user_id', $1, true)",
			userID.String(),
		); err != nil {
			_ = tx.Rollback(ctx)
			return nil, fmt.Errorf("failed to set RLS context for user %s: %w", userID, err)
		}
	}

	return tx, nil
}

// BeginInviteTokenTx starts a transaction scoped to a single SHA-256 invitation token hash
// via app.invite_token_hash so public preview/accept routes can inspect the matching
// invitation under FORCE ROW LEVEL SECURITY without bypassing RLS.
func BeginInviteTokenTx(ctx context.Context, pool *pgxpool.Pool, tokenHash string) (pgx.Tx, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin invite transaction: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.invite_token_hash', $1, true)", tokenHash); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("failed to set invite token RLS context: %w", err)
	}
	return tx, nil
}

// BeginPlatformInviteTokenTx starts a transaction scoped to a single SHA-256 platform
// invitation token hash via app.platform_invite_token_hash so public signup validation
// routes can inspect the matching invitation under FORCE ROW LEVEL SECURITY.
func BeginPlatformInviteTokenTx(ctx context.Context, pool *pgxpool.Pool, tokenHash string) (pgx.Tx, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin platform invite transaction: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.platform_invite_token_hash', $1, true)", tokenHash); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("failed to set platform invite token RLS context: %w", err)
	}
	return tx, nil
}

// BeginPlatformAdminTx starts a transaction with transaction-local
// app.platform_admin_mode = 'true' so platform admin metadata views and SECURITY DEFINER
// helpers execute without loosening tenant ledger RLS.
func BeginPlatformAdminTx(ctx context.Context, pool *pgxpool.Pool) (pgx.Tx, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin platform admin transaction: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.platform_admin_mode', 'true', true)"); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("failed to set platform admin mode context: %w", err)
	}
	return tx, nil
}

// BeginPlatformAdminSerializableTx starts a SERIALIZABLE transaction with
// app.platform_admin_mode = 'true' for atomic single-use invite redemption.
func BeginPlatformAdminSerializableTx(ctx context.Context, pool *pgxpool.Pool) (pgx.Tx, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, fmt.Errorf("failed to begin serializable platform admin transaction: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.platform_admin_mode', 'true', true)"); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("failed to set platform admin mode context: %w", err)
	}
	return tx, nil
}

// WithPlatformAdminTx executes fn inside a transaction with app.platform_admin_mode = 'true',
// automatically rolling back on error or panic.
func WithPlatformAdminTx(ctx context.Context, pool *pgxpool.Pool, fn TxFunc) (err error) {
	tx, err := BeginPlatformAdminTx(ctx, pool)
	if err != nil {
		return err
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p)
		} else if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit platform admin transaction: %w", err)
	}

	return nil
}

// WithWorkspaceTx executes fn inside a database transaction scoped with Row-Level Security
// by injecting the authenticated user's ID into app.current_user_id (and optional
// app.current_workspace_id from ctx). It rolls back automatically if fn returns an error or panics.
func WithWorkspaceTx(ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID, fn TxFunc) (err error) {
	tx, err := BeginWorkspaceTx(ctx, pool, userID)
	if err != nil {
		return err
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p)
		} else if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// ActiveWorkspaceID resolves the active workspace ID for the transaction's
// app.current_workspace_id / app.current_user_id settings, matching user_preferences.demo_mode_enabled.
// Filtering explicitly by workspace_id protects queries even when connected as a DB superuser.
//
// When ctx carries a workspace already verified by the RequireWorkspace middleware
// (WithVerifiedWorkspaceID), the verification query is skipped entirely: membership and
// the demo-mode match were checked against PostgreSQL at the start of the same request.
func ActiveWorkspaceID(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
	if wsID, ok := VerifiedWorkspaceIDFromContext(ctx); ok {
		// Trust the marker only when the workspace ID attached to ctx — the one
		// BeginWorkspaceTx injects into app.current_workspace_id — is absent or
		// identical. WithWorkspaceID clears a stale marker on override, but a
		// context built in the opposite order (marker set after a different
		// workspace ID) must not let the marker short-circuit verification of a
		// transaction scoped to another workspace.
		if ctxWS, hasCtxWS := WorkspaceIDFromContext(ctx); !hasCtxWS || ctxWS == wsID {
			return wsID, nil
		}
	}
	if wsID, ok := WorkspaceIDFromContext(ctx); ok {
		var verified uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT w.id
			FROM workspaces w
			JOIN workspace_members wm ON wm.workspace_id = w.id
			WHERE w.id = $1
			  AND wm.user_id = current_app_user_id()
			  AND w.is_demo = COALESCE(
			      (SELECT up.demo_mode_enabled FROM user_preferences up WHERE up.user_id = current_app_user_id()),
			      FALSE
			  )
		`, wsID).Scan(&verified)
		if err == nil {
			return verified, nil
		}
	}

	var workspaceID uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT w.id
		FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id
		WHERE wm.user_id = current_app_user_id()
		  AND w.is_demo = COALESCE(
		      (SELECT up.demo_mode_enabled FROM user_preferences up WHERE up.user_id = current_app_user_id()),
		      FALSE
		  )
		ORDER BY (wm.role = 'owner') DESC, w.created_at ASC
		LIMIT 1
	`).Scan(&workspaceID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to resolve active workspace_id: %w", err)
	}
	return workspaceID, nil
}
