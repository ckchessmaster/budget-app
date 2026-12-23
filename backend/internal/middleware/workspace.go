package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type WorkspaceRole string

const (
	RoleOwner    WorkspaceRole = "owner"
	RoleMember   WorkspaceRole = "member"
	RoleReadOnly WorkspaceRole = "read_only"
)

const WorkspaceContextKey ContextKey = "workspace_context"

var ErrWorkspaceNotFound = errors.New("workspace_context not found in context")

type WorkspaceContext struct {
	WorkspaceID uuid.UUID
	UserID      uuid.UUID
	Role        WorkspaceRole
	IsDemo      bool
}

func WithWorkspaceContext(ctx context.Context, wc WorkspaceContext) context.Context {
	return context.WithValue(ctx, WorkspaceContextKey, wc)
}

func GetWorkspaceContext(ctx context.Context) (WorkspaceContext, error) {
	val, ok := ctx.Value(WorkspaceContextKey).(WorkspaceContext)
	if !ok || val.WorkspaceID == uuid.Nil {
		return WorkspaceContext{}, ErrWorkspaceNotFound
	}
	return val, nil
}

// rosterSyncState is the pre-existing ownership/roster state read alongside workspace
// resolution in the same round-trip, so syncWorkspaceOwnershipAndRosterTx can skip any
// write that would not change a row. The old unconditional per-request upsert took a
// (workspace_id, user_id) row lock on workspace_roster that serialized every parallel
// request in a page-load burst against the same row.
type rosterSyncState struct {
	ownerUserID   *uuid.UUID // workspaces.owner_user_id (NULL when unset or row hidden)
	hasOwnerRow   bool       // workspace_owners entry exists for this workspace
	hasRosterRow  bool       // workspace_roster entry exists for (workspace, user)
	rosterRole    string
	rosterEmail   string
	rosterDisplay string
}

// rosterStateColumns renders the ownership/roster state SELECT fragment for workspace
// row alias "w" and the given user-ID placeholder. Kept as one fragment so the resolved
// state and the sync decision can never drift apart.
func rosterStateColumns(userParam string) string {
	return `
	w.owner_user_id,
	EXISTS(SELECT 1 FROM workspace_owners wo WHERE wo.workspace_id = w.id),
	EXISTS(SELECT 1 FROM workspace_roster wr WHERE wr.workspace_id = w.id AND wr.user_id = ` + userParam + `),
	COALESCE((SELECT wr.role FROM workspace_roster wr WHERE wr.workspace_id = w.id AND wr.user_id = ` + userParam + `), ''),
	COALESCE((SELECT wr.email FROM workspace_roster wr WHERE wr.workspace_id = w.id AND wr.user_id = ` + userParam + `), ''),
	COALESCE((SELECT wr.display_name FROM workspace_roster wr WHERE wr.workspace_id = w.id AND wr.user_id = ` + userParam + `), '')`
}

// RequireWorkspace resolves the X-Workspace-ID header (or falls back to the user's
// owned/first workspace matching demo_mode_enabled), verifies active membership in
// workspace_members, lazily ensures owner/roster consistency, and injects both
// WorkspaceContext and db.WithWorkspaceID onto the request context.
//
// The membership/demo-mode verification is live on every request (nothing is cached),
// but it costs one round-trip per path instead of three, and the ownership/roster sync
// only writes when a row is actually missing or stale.
func RequireWorkspace(pool *pgxpool.Pool, provisioner workspace.Provisioner) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dbStart := time.Now()
			defer func() { AddStage(r.Context(), "workspace", time.Since(dbStart)) }()

			userID, err := GetUserID(r.Context())
			if err != nil {
				writeErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			var requestedWS uuid.UUID
			if rawHeader := strings.TrimSpace(r.Header.Get("X-Workspace-ID")); rawHeader != "" {
				parsed, parseErr := uuid.Parse(rawHeader)
				if parseErr != nil || parsed == uuid.Nil {
					writeErrorJSON(w, http.StatusBadRequest, "invalid_workspace_id")
					return
				}
				requestedWS = parsed
			}

			var (
				resolved       WorkspaceContext
				resolveState   rosterSyncState
				forbidden      bool
				needsProvision bool
			)

			// Lookup transaction intentionally omits app.current_workspace_id so it can
			// inspect the caller's memberships and validate X-Workspace-ID.
			lookupCtx := r.Context()
			email := GetUserEmail(lookupCtx)
			displayName := GetUserName(lookupCtx)

			err = db.WithWorkspaceTx(lookupCtx, pool, userID, func(tx pgx.Tx) error {
				// Path A: requested workspace. One round-trip resolves the membership role,
				// workspace visibility, demo preference, and the current ownership/roster
				// state. RLS hides a workspaces row whose is_demo does not match
				// user_preferences.demo_mode_enabled, so a nil wsIsDemo here means the
				// header is stale (e.g. set before toggling Demo Mode) and resolution
				// falls through to Path B. The membership row stays visible either way,
				// which is what distinguishes "stale header" from "not a member".
				if requestedWS != uuid.Nil {
					var (
						demoEnabled bool
						roleStr     string
						wsIsDemo    *bool
					)
					err := tx.QueryRow(lookupCtx, `
						SELECT
							COALESCE((SELECT up.demo_mode_enabled FROM user_preferences up WHERE up.user_id = $2), FALSE),
							wm.role,
							w.is_demo,
							`+rosterStateColumns("$2")+`
						FROM workspace_members wm
						LEFT JOIN workspaces w ON w.id = wm.workspace_id
						WHERE wm.workspace_id = $1 AND wm.user_id = $2
					`, requestedWS, userID).Scan(
						&demoEnabled, &roleStr, &wsIsDemo,
						&resolveState.ownerUserID, &resolveState.hasOwnerRow, &resolveState.hasRosterRow,
						&resolveState.rosterRole, &resolveState.rosterEmail, &resolveState.rosterDisplay,
					)
					if errors.Is(err, pgx.ErrNoRows) {
						// No membership row: the caller may not use this workspace.
						forbidden = true
						return nil
					}
					if err != nil {
						return err
					}
					if wsIsDemo != nil && *wsIsDemo == demoEnabled {
						resolved = WorkspaceContext{
							WorkspaceID: requestedWS,
							UserID:      userID,
							Role:        WorkspaceRole(roleStr),
							IsDemo:      *wsIsDemo,
						}
						return syncWorkspaceOwnershipAndRosterTx(lookupCtx, tx, resolved, email, displayName, resolveState)
					}
					// Workspace hidden by RLS or demo mismatch: fall through to Path B.
				}

				if resolved.WorkspaceID == uuid.Nil {
					var (
						wsID    uuid.UUID
						roleStr string
						isDemo  bool
					)
					// Path B: the caller's workspace matching the live demo_mode_enabled
					// preference, owner-preferred then oldest. The demo predicate lives in
					// SQL so the whole resolution stays one round-trip.
					scanDefault := func(demoPredicate string) error {
						return tx.QueryRow(lookupCtx, `
							SELECT w.id, wm.role, w.is_demo,
								`+rosterStateColumns("$1")+`
							FROM workspaces w
							JOIN workspace_members wm ON wm.workspace_id = w.id
							WHERE wm.user_id = $1 AND w.is_demo = `+demoPredicate+`
							ORDER BY (wm.role = 'owner') DESC, w.created_at ASC
							LIMIT 1
						`, userID).Scan(
							&wsID, &roleStr, &isDemo,
							&resolveState.ownerUserID, &resolveState.hasOwnerRow, &resolveState.hasRosterRow,
							&resolveState.rosterRole, &resolveState.rosterEmail, &resolveState.rosterDisplay,
						)
					}
					demoPredicate := `COALESCE((SELECT up.demo_mode_enabled FROM user_preferences up WHERE up.user_id = $1), FALSE)`
					err := scanDefault(demoPredicate)
					if errors.Is(err, pgx.ErrNoRows) {
						var demoEnabled bool
						if pErr := tx.QueryRow(lookupCtx, `
							SELECT COALESCE((SELECT demo_mode_enabled FROM user_preferences WHERE user_id = $1), FALSE)
						`, userID).Scan(&demoEnabled); pErr != nil {
							return pErr
						}
						if demoEnabled {
							// Stale demo preference with missing demo workspace -> reset and
							// fall back to the real workspace.
							if _, uErr := tx.Exec(lookupCtx, `
								UPDATE user_preferences SET demo_mode_enabled = FALSE, updated_at = NOW() WHERE user_id = $1
							`, userID); uErr != nil {
								return uErr
							}
							err = scanDefault("FALSE")
						}
						if errors.Is(err, pgx.ErrNoRows) {
							needsProvision = true
							return nil
						}
					}
					if err != nil {
						return err
					}
					resolved = WorkspaceContext{
						WorkspaceID: wsID,
						UserID:      userID,
						Role:        WorkspaceRole(roleStr),
						IsDemo:      isDemo,
					}
					return syncWorkspaceOwnershipAndRosterTx(lookupCtx, tx, resolved, email, displayName, resolveState)
				}
				return nil
			})
			if err != nil {
				writeErrorJSON(w, http.StatusInternalServerError, "failed_to_resolve_workspace")
				return
			}
			if forbidden {
				writeErrorJSON(w, http.StatusForbidden, "workspace_forbidden")
				return
			}

			if needsProvision {
				if provisioner == nil {
					writeErrorJSON(w, http.StatusNotFound, "workspace_not_found")
					return
				}
				prov, pErr := provisioner.EnsureWorkspaceProvisioned(lookupCtx, pool, userID)
				if pErr != nil {
					writeErrorJSON(w, http.StatusInternalServerError, "failed_to_provision_workspace")
					return
				}
				resolved = WorkspaceContext{
					WorkspaceID: prov.WorkspaceID,
					UserID:      userID,
					Role:        WorkspaceRole(prov.Role),
					IsDemo:      prov.IsDemo,
				}
				if resolved.Role == "" {
					resolved.Role = RoleOwner
				}
				if email != "" || displayName != "" {
					_ = db.WithWorkspaceTx(db.WithWorkspaceID(lookupCtx, resolved.WorkspaceID), pool, userID, func(tx pgx.Tx) error {
						return syncWorkspaceOwnershipAndRosterTx(lookupCtx, tx, resolved, email, displayName, rosterSyncState{})
					})
				}
			}

			ctx := WithWorkspaceContext(r.Context(), resolved)
			ctx = db.WithWorkspaceID(ctx, resolved.WorkspaceID)
			// Membership and the demo-mode match were verified against PostgreSQL at the
			// start of this request; ActiveWorkspaceID may trust that for the rest of it.
			ctx = db.WithVerifiedWorkspaceID(ctx, resolved.WorkspaceID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func syncWorkspaceOwnershipAndRosterTx(
	ctx context.Context,
	tx pgx.Tx,
	wc WorkspaceContext,
	email string,
	displayName string,
	state rosterSyncState,
) error {
	if wc.Role == RoleOwner {
		if state.ownerUserID == nil {
			if _, err := tx.Exec(ctx, `
				UPDATE workspaces SET owner_user_id = $2
				WHERE id = $1 AND owner_user_id IS NULL
			`, wc.WorkspaceID, wc.UserID); err != nil {
				return err
			}
		}
		if !state.hasOwnerRow {
			if _, err := tx.Exec(ctx, `
				INSERT INTO workspace_owners (workspace_id, owner_user_id)
				VALUES ($1, $2)
				ON CONFLICT (workspace_id) DO NOTHING
			`, wc.WorkspaceID, wc.UserID); err != nil {
				return err
			}
		}
	}

	// Effective roster values follow the old upsert semantics: the incoming role always
	// wins, and email/display_name only overwrite when the incoming value is non-empty.
	newRole := string(wc.Role)
	newEmail := email
	if newEmail == "" {
		newEmail = state.rosterEmail
	}
	newDisplay := displayName
	if newDisplay == "" {
		newDisplay = state.rosterDisplay
	}

	if !state.hasRosterRow {
		_, err := tx.Exec(ctx, `
			INSERT INTO workspace_roster (workspace_id, user_id, role, email, display_name)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (workspace_id, user_id) DO NOTHING
		`, wc.WorkspaceID, wc.UserID, newRole, email, displayName)
		return err
	}
	if newRole == state.rosterRole && newEmail == state.rosterEmail && newDisplay == state.rosterDisplay {
		// Nothing would change: skip the write so parallel requests do not contend on the
		// (workspace_id, user_id) row lock.
		return nil
	}
	_, err := tx.Exec(ctx, `
		UPDATE workspace_roster
		SET role = $3, email = $4, display_name = $5
		WHERE workspace_id = $1 AND user_id = $2
	`, wc.WorkspaceID, wc.UserID, newRole, newEmail, newDisplay)
	return err
}

// RequireRole enforces role-based access control on route groups.
func RequireRole(allowed ...WorkspaceRole) func(http.Handler) http.Handler {
	allowedSet := make(map[WorkspaceRole]struct{}, len(allowed))
	for _, role := range allowed {
		allowedSet[role] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := GetUserID(r.Context()); err != nil {
				writeErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			wc, err := GetWorkspaceContext(r.Context())
			if err != nil {
				writeErrorJSON(w, http.StatusForbidden, "forbidden")
				return
			}
			if _, ok := allowedSet[wc.Role]; !ok {
				writeErrorJSON(w, http.StatusForbidden, "forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
