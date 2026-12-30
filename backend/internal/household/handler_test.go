package household_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/household"
	"github.com/ckchessmaster/budget-app/backend/internal/idp"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openHouseholdTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminURL := os.Getenv("DATABASE_URL")
	if adminURL == "" {
		adminURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}
	appURL := os.Getenv("TEST_DATABASE_URL")
	if appURL == "" {
		appURL = "postgres://budget_app_user:budgetpass@localhost:5432/budgetdb?sslmode=disable"
	}

	adminPool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Skipf("skipping household DB test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping household DB test (postgres unreachable): %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping household DB test (app connect): %v", err)
	}
	t.Cleanup(func() {
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool
}

type stubVerifier struct {
	users map[string]middleware.TokenClaims
}

func (v *stubVerifier) Verify(_ context.Context, rawToken string) (string, error) {
	c, ok := v.users[rawToken]
	if !ok {
		return "", middleware.ErrInvalidToken
	}
	return c.Subject, nil
}

func (v *stubVerifier) VerifyClaims(_ context.Context, rawToken string) (middleware.TokenClaims, error) {
	c, ok := v.users[rawToken]
	if !ok {
		return middleware.TokenClaims{}, middleware.ErrInvalidToken
	}
	return c, nil
}

type stubInviteWorkflow struct {
	started []uuid.UUID
}

func (s *stubInviteWorkflow) Start(_ context.Context, scope temporalinternal.SyncScope, invitationID uuid.UUID) (string, error) {
	s.started = append(s.started, invitationID)
	return "workspace-invite-" + scope.WorkspaceID.String() + "-" + invitationID.String(), nil
}

type stubIDP struct {
	user             idp.ProvisionedUser
	liveInvitations  map[string]string
	deletedInvitePKs []string
	onDeleteInvite   func(pk string)
}

func (s *stubIDP) LookupOrPrepareUser(_ context.Context, email string) (idp.ProvisionedUser, error) {
	u := s.user
	u.Email = email
	return u, nil
}

func (s *stubIDP) EnsureEnrollmentInvitation(_ context.Context, existingPK, email string, _ time.Time, nextURL string) (idp.InvitationResult, error) {
	if s.liveInvitations == nil {
		s.liveInvitations = make(map[string]string)
	}
	if existingPK != "" {
		if storedEmail, ok := s.liveInvitations[existingPK]; ok && strings.EqualFold(storedEmail, email) {
			return idp.InvitationResult{
				InvitationPK:  existingPK,
				EnrollmentURL: "https://authentik.example.com/if/flow/budget-enrollment/?itoken=" + existingPK + "&next=" + url.QueryEscape(nextURL),
				Reused:        true,
			}, nil
		}
	}
	newPK := "ak-ws-" + uuid.NewString()[:8]
	s.liveInvitations[newPK] = strings.ToLower(strings.TrimSpace(email))
	return idp.InvitationResult{
		InvitationPK:  newPK,
		EnrollmentURL: "https://authentik.example.com/if/flow/budget-enrollment/?itoken=" + newPK + "&next=" + url.QueryEscape(nextURL),
		Reused:        false,
	}, nil
}

func (s *stubIDP) DeleteInvitation(_ context.Context, invitationPK string) error {
	s.deletedInvitePKs = append(s.deletedInvitePKs, invitationPK)
	delete(s.liveInvitations, invitationPK)
	if s.onDeleteInvite != nil {
		hook := s.onDeleteInvite
		s.onDeleteInvite = nil
		hook(invitationPK)
	}
	return nil
}

func decryptInviteTokenFromDB(t *testing.T, adminPool *pgxpool.Pool, vault crypto.Vault, invID uuid.UUID) string {
	t.Helper()
	var sealed string
	if err := adminPool.QueryRow(context.Background(), `
		SELECT COALESCE(encrypted_pending_token, '') FROM workspace_invitations WHERE id = $1
	`, invID).Scan(&sealed); err != nil {
		t.Fatalf("read staged token: %v", err)
	}
	if sealed == "" {
		t.Fatal("expected staged encrypted_pending_token to be non-empty")
	}
	raw, err := vault.Decrypt(sealed)
	if err != nil {
		t.Fatalf("decrypt staged token: %v", err)
	}
	return raw
}

func TestHouseholdInvitationsEndToEnd(t *testing.T) {
	adminPool, appPool := openHouseholdTestPools(t)
	ctx := context.Background()

	ownerID := uuid.New()
	inviteeID := uuid.New()
	otherUserID := uuid.New()
	wsID := uuid.New()

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspaces (id, name, is_demo, owner_user_id)
		VALUES ($1, 'Kingdon Household', FALSE, $2)
	`, wsID, ownerID); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner')
	`, wsID, ownerID); err != nil {
		t.Fatalf("seed owner member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE owner_user_id IN ($1, $2)", ownerID, inviteeID)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})

	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("vault: %v", err)
	}
	prov := workspace.NewProvisioner()
	wfStub := &stubInviteWorkflow{}
	idpStub := &stubIDP{
		user: idp.ProvisionedUser{
			IsNewUser:          true,
			EnrollmentRequired: true,
		},
	}
	verifier := &stubVerifier{
		users: map[string]middleware.TokenClaims{
			"owner-jwt":    {Subject: ownerID.String(), Email: "chris@example.com", Name: "Chris Kingdon"},
			"jane-jwt":     {Subject: inviteeID.String(), Email: "jane@example.com", Name: "Jane Kingdon"},
			"other-jwt":    {Subject: otherUserID.String(), Email: "someoneelse@example.com", Name: "Other"},
			"no-email-jwt": {Subject: otherUserID.String(), Email: "", Name: "No Email"},
		},
	}

	h := household.NewHandler(appPool, vault, prov, idpStub, verifier, wfStub, nil, "https://budget.example.com")
	r := chi.NewRouter()
	household.RegisterPublicRoutes(r, h)
	r.Group(func(authRouter chi.Router) {
		authRouter.Use(middleware.AuthMiddleware(verifier))
		household.RegisterUserRoutes(authRouter, h)
		authRouter.Group(func(wsRouter chi.Router) {
			wsRouter.Use(middleware.RequireWorkspace(appPool, prov))
			household.RegisterWorkspaceRoutes(wsRouter, h)
		})
	})

	doJSON := func(method, path, token, wsHeader string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if wsHeader != "" {
			req.Header.Set("X-Workspace-ID", wsHeader)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Owner creates an invitation -> Temporal workflow dispatched & raw token omitted from response
	createRec := doJSON(http.MethodPost, "/api/v1/workspace/invitations", "owner-jwt", wsID.String(), map[string]string{
		"email": "jane@example.com",
		"role":  "member",
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create invite = %d (%s), want 201", createRec.Code, createRec.Body.String())
	}
	if strings.Contains(createRec.Body.String(), "token") {
		t.Fatalf("create invite response leaked token field: %s", createRec.Body.String())
	}
	var createdInv household.InvitationDTO
	_ = json.Unmarshal(createRec.Body.Bytes(), &createdInv)
	if len(wfStub.started) != 1 || wfStub.started[0] != createdInv.ID {
		t.Fatalf("expected workflow dispatch for %s, got %v", createdInv.ID, wfStub.started)
	}

	firstRawToken := decryptInviteTokenFromDB(t, adminPool, vault, createdInv.ID)

	// 2. Resend rotates token_hash and resets expiry
	resendRec := doJSON(http.MethodPost, "/api/v1/workspace/invitations/"+createdInv.ID.String()+"/resend", "owner-jwt", wsID.String(), nil)
	if resendRec.Code != http.StatusOK {
		t.Fatalf("resend invite = %d (%s), want 200", resendRec.Code, resendRec.Body.String())
	}
	if len(wfStub.started) != 2 {
		t.Fatalf("expected 2 workflow dispatches after resend, got %d", len(wfStub.started))
	}
	rotatedRawToken := decryptInviteTokenFromDB(t, adminPool, vault, createdInv.ID)
	if rotatedRawToken == firstRawToken {
		t.Fatal("expected resend to rotate raw token")
	}

	// Old token must now 404 on preview
	oldPreview := doJSON(http.MethodGet, "/api/v1/invitations/preview?token="+url.QueryEscape(firstRawToken), "", "", nil)
	if oldPreview.Code != http.StatusNotFound {
		t.Fatalf("old token preview = %d, want 404", oldPreview.Code)
	}

	// 3. Preview with mismatched signed-in JWT reports email_mismatch=true, and accept returns 403
	mismatchPreview := doJSON(http.MethodGet, "/api/v1/invitations/preview?token="+url.QueryEscape(rotatedRawToken), "other-jwt", "", nil)
	if mismatchPreview.Code != http.StatusOK {
		t.Fatalf("mismatch preview = %d (%s)", mismatchPreview.Code, mismatchPreview.Body.String())
	}
	var prevDTO household.InvitePreviewDTO
	_ = json.Unmarshal(mismatchPreview.Body.Bytes(), &prevDTO)
	if !prevDTO.EmailMismatch || prevDTO.WorkspaceName != "Kingdon Household" {
		t.Fatalf("unexpected preview DTO: %+v", prevDTO)
	}

	mismatchAccept := doJSON(http.MethodPost, "/api/v1/invitations/accept", "other-jwt", "", map[string]string{
		"token": rotatedRawToken,
		"name":  "Someone Else",
	})
	if mismatchAccept.Code != http.StatusForbidden {
		t.Fatalf("email mismatch accept = %d (%s), want 403", mismatchAccept.Code, mismatchAccept.Body.String())
	}

	// Bearer JWT missing an email claim must NOT bypass the email check or bind claims.Subject.
	noEmailAccept := doJSON(http.MethodPost, "/api/v1/invitations/accept", "no-email-jwt", "", map[string]string{
		"token": rotatedRawToken,
	})
	if noEmailAccept.Code != http.StatusForbidden {
		t.Fatalf("missing email claim accept = %d (%s), want 403", noEmailAccept.Code, noEmailAccept.Body.String())
	}

	// 4. Phase 1 unauthenticated accept for net-new user mints enrollment invitation without adding membership
	acceptRec := doJSON(http.MethodPost, "/api/v1/invitations/accept", "", "", map[string]string{
		"token": rotatedRawToken,
	})
	if acceptRec.Code != http.StatusOK {
		t.Fatalf("accept invite phase 1 = %d (%s), want 200", acceptRec.Code, acceptRec.Body.String())
	}
	var acceptResp household.AcceptInviteResponse
	_ = json.Unmarshal(acceptRec.Body.Bytes(), &acceptResp)
	if acceptResp.WorkspaceID != wsID || !acceptResp.IsNewUser || !acceptResp.EnrollmentRequired || !strings.Contains(acceptResp.RedirectURL, "/if/flow/budget-enrollment/?itoken=") {
		t.Fatalf("unexpected phase 1 accept response: %+v", acceptResp)
	}

	var memberCount int
	_ = adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, wsID, inviteeID).Scan(&memberCount)
	if memberCount != 0 {
		t.Fatalf("expected 0 workspace_members before enrollment completion, got %d", memberCount)
	}

	// Phase 1 retry reuses existing authentik_invitation_pk; deleting from mock triggers graceful remint.
	var storedPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM workspace_invitations WHERE id = $1`, createdInv.ID).Scan(&storedPK)
	if storedPK == "" {
		t.Fatal("expected authentik_invitation_pk to be persisted after phase 1")
	}
	_ = idpStub.DeleteInvitation(ctx, storedPK)
	remintRec := doJSON(http.MethodPost, "/api/v1/invitations/accept", "", "", map[string]string{
		"token": rotatedRawToken,
	})
	if remintRec.Code != http.StatusOK {
		t.Fatalf("remint accept invite = %d (%s), want 200", remintRec.Code, remintRec.Body.String())
	}
	var remintedPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM workspace_invitations WHERE id = $1`, createdInv.ID).Scan(&remintedPK)
	if remintedPK == "" || remintedPK == storedPK {
		t.Fatalf("expected new pk after 404/delete, old=%q new=%q", storedPK, remintedPK)
	}

	// Phase 2 authenticated completion inserts membership + roster using verified JWT subject and marks ACCEPTED
	completeRec := doJSON(http.MethodPost, "/api/v1/invitations/accept", "jane-jwt", "", map[string]string{
		"token": rotatedRawToken,
	})
	if completeRec.Code != http.StatusOK {
		t.Fatalf("accept invite phase 2 = %d (%s), want 200", completeRec.Code, completeRec.Body.String())
	}
	var completeResp household.AcceptInviteResponse
	_ = json.Unmarshal(completeRec.Body.Bytes(), &completeResp)
	if completeResp.WorkspaceID != wsID || completeResp.IsNewUser || completeResp.EnrollmentRequired {
		t.Fatalf("unexpected phase 2 accept response: %+v", completeResp)
	}

	// Re-accepting the same token returns 409 Conflict
	reAcceptRec := doJSON(http.MethodPost, "/api/v1/invitations/accept", "jane-jwt", "", map[string]string{
		"token": rotatedRawToken,
	})
	if reAcceptRec.Code != http.StatusConflict {
		t.Fatalf("re-accept = %d, want 409", reAcceptRec.Code)
	}

	// 5. Invitee creates their own personal workspace once, and second attempt returns 409
	createPersonal := doJSON(http.MethodPost, "/api/v1/workspaces", "jane-jwt", "", map[string]string{
		"name": "Jane's Personal Budget",
	})
	if createPersonal.Code != http.StatusCreated {
		t.Fatalf("create personal workspace = %d (%s), want 201", createPersonal.Code, createPersonal.Body.String())
	}
	secondPersonal := doJSON(http.MethodPost, "/api/v1/workspaces", "jane-jwt", "", map[string]string{
		"name": "Another Budget",
	})
	if secondPersonal.Code != http.StatusConflict {
		t.Fatalf("second personal workspace = %d (%s), want 409", secondPersonal.Code, secondPersonal.Body.String())
	}

	// GET /api/v1/workspaces returns both workspaces for Jane
	wsListRec := doJSON(http.MethodGet, "/api/v1/workspaces", "jane-jwt", "", nil)
	if wsListRec.Code != http.StatusOK {
		t.Fatalf("list workspaces = %d", wsListRec.Code)
	}
	var summaries []workspace.WorkspaceSummary
	_ = json.Unmarshal(wsListRec.Body.Bytes(), &summaries)
	if len(summaries) != 2 {
		t.Fatalf("expected 2 workspaces for Jane, got %d (%s)", len(summaries), wsListRec.Body.String())
	}

	// 6. Owner changes Jane's role to read_only; member list reflects it; owner cannot remove self
	roleRec := doJSON(http.MethodPatch, "/api/v1/workspace/members/"+inviteeID.String(), "owner-jwt", wsID.String(), map[string]string{
		"role": "read_only",
	})
	if roleRec.Code != http.StatusOK {
		t.Fatalf("update role = %d (%s)", roleRec.Code, roleRec.Body.String())
	}

	selfRemoveOwner := doJSON(http.MethodDelete, "/api/v1/workspace/members/"+ownerID.String(), "owner-jwt", wsID.String(), nil)
	if selfRemoveOwner.Code != http.StatusBadRequest {
		t.Fatalf("owner self-remove = %d, want 400", selfRemoveOwner.Code)
	}

	// Jane self-leaves the household workspace -> 204
	selfLeave := doJSON(http.MethodDelete, "/api/v1/workspace/members/"+inviteeID.String(), "jane-jwt", wsID.String(), nil)
	if selfLeave.Code != http.StatusNoContent {
		t.Fatalf("member self-leave = %d (%s), want 204", selfLeave.Code, selfLeave.Body.String())
	}

	// 7. Expired invitation returns 410 Gone
	expInvRec := doJSON(http.MethodPost, "/api/v1/workspace/invitations", "owner-jwt", wsID.String(), map[string]string{
		"email": "expired@example.com",
		"role":  "read_only",
	})
	if expInvRec.Code != http.StatusCreated {
		t.Fatalf("create expired test invite = %d (%s)", expInvRec.Code, expInvRec.Body.String())
	}
	var expInv household.InvitationDTO
	_ = json.Unmarshal(expInvRec.Body.Bytes(), &expInv)
	expToken := decryptInviteTokenFromDB(t, adminPool, vault, expInv.ID)
	if _, err := adminPool.Exec(ctx, `UPDATE workspace_invitations SET expires_at = NOW() - INTERVAL '1 hour' WHERE id = $1`, expInv.ID); err != nil {
		t.Fatalf("backdate expiry: %v", err)
	}
	expAccept := doJSON(http.MethodPost, "/api/v1/invitations/accept", "", "", map[string]string{
		"token": expToken,
		"name":  "Late User",
	})
	if expAccept.Code != http.StatusGone {
		t.Fatalf("expired accept = %d (%s), want 410", expAccept.Code, expAccept.Body.String())
	}

	// 8. Resend and Revoke delete any linked Authentik invitation PK and clear the column.
	revInvRec := doJSON(http.MethodPost, "/api/v1/workspace/invitations", "owner-jwt", wsID.String(), map[string]string{
		"email": "revoke@example.com",
		"role":  "member",
	})
	if revInvRec.Code != http.StatusCreated {
		t.Fatalf("create revoke test invite = %d (%s)", revInvRec.Code, revInvRec.Body.String())
	}
	var revInv household.InvitationDTO
	_ = json.Unmarshal(revInvRec.Body.Bytes(), &revInv)
	revToken := decryptInviteTokenFromDB(t, adminPool, vault, revInv.ID)
	_ = doJSON(http.MethodPost, "/api/v1/invitations/accept", "", "", map[string]string{"token": revToken})
	var revAKPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM workspace_invitations WHERE id = $1`, revInv.ID).Scan(&revAKPK)
	if revAKPK == "" {
		t.Fatal("expected authentik_invitation_pk before resend/revoke")
	}
	prevDelCount := len(idpStub.deletedInvitePKs)
	resendRev := doJSON(http.MethodPost, "/api/v1/workspace/invitations/"+revInv.ID.String()+"/resend", "owner-jwt", wsID.String(), nil)
	if resendRev.Code != http.StatusOK {
		t.Fatalf("resend with ak pk = %d (%s)", resendRev.Code, resendRev.Body.String())
	}
	if len(idpStub.deletedInvitePKs) != prevDelCount+1 || idpStub.deletedInvitePKs[len(idpStub.deletedInvitePKs)-1] != revAKPK {
		t.Fatalf("expected resend to delete %q, got %v", revAKPK, idpStub.deletedInvitePKs)
	}
	revToken2 := decryptInviteTokenFromDB(t, adminPool, vault, revInv.ID)
	_ = doJSON(http.MethodPost, "/api/v1/invitations/accept", "", "", map[string]string{"token": revToken2})
	var revAKPK2 string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM workspace_invitations WHERE id = $1`, revInv.ID).Scan(&revAKPK2)

	// Simulate concurrent mint during revoke DeleteInvitation -> CAS loop retries and deletes the new PK too.
	idpStub.onDeleteInvite = func(_ string) {
		_, _ = adminPool.Exec(ctx, `UPDATE workspace_invitations SET authentik_invitation_pk = 'ak-ws-concurrent' WHERE id = $1`, revInv.ID)
	}
	delRec := doJSON(http.MethodDelete, "/api/v1/workspace/invitations/"+revInv.ID.String(), "owner-jwt", wsID.String(), nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("revoke invite = %d (%s), want 204", delRec.Code, delRec.Body.String())
	}
	if len(idpStub.deletedInvitePKs) < 2 || idpStub.deletedInvitePKs[len(idpStub.deletedInvitePKs)-2] != revAKPK2 || idpStub.deletedInvitePKs[len(idpStub.deletedInvitePKs)-1] != "ak-ws-concurrent" {
		t.Fatalf("expected revoke CAS loop to delete %q then 'ak-ws-concurrent', got %v", revAKPK2, idpStub.deletedInvitePKs)
	}

	// Reference activities package so unused import check doesn't trigger if refactored
	_ = activities.InviteEmailInput{}
	_ = db.WithWorkspaceID
}
