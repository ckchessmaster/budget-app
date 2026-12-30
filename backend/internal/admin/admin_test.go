package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/admin"
	"github.com/ckchessmaster/budget-app/backend/internal/idp"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openAdminTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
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
		t.Skipf("skipping admin DB test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping admin DB test (postgres unreachable): %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping admin DB test (app connect): %v", err)
	}
	t.Cleanup(func() {
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool
}

type mockIDPAdmin struct {
	mu          sync.Mutex
	activeCalls []struct {
		id     uuid.UUID
		active bool
	}
	deletedIDs        []uuid.UUID
	deletedInvitePKs  []string
	existingEmails    map[string]bool
	liveInvitations   map[string]string // pk -> email
	ensureInviteCalls int
	deleteInviteErr   error
	onDeleteInvite    func(pk string)
}

func (m *mockIDPAdmin) EmailExists(_ context.Context, email string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.existingEmails[strings.ToLower(strings.TrimSpace(email))], nil
}

func (m *mockIDPAdmin) EnsureEnrollmentInvitation(_ context.Context, existingPK, email string, _ time.Time, nextURL string) (idp.InvitationResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureInviteCalls++
	if m.liveInvitations == nil {
		m.liveInvitations = make(map[string]string)
	}
	if existingPK != "" {
		if storedEmail, ok := m.liveInvitations[existingPK]; ok && strings.EqualFold(storedEmail, email) {
			return idp.InvitationResult{
				InvitationPK:  existingPK,
				EnrollmentURL: "https://auth.example.com/if/flow/budget-enrollment/?itoken=" + existingPK + "&next=" + url.QueryEscape(nextURL),
				Reused:        true,
			}, nil
		}
	}
	newPK := "ak-inv-" + uuid.NewString()[:8]
	m.liveInvitations[newPK] = strings.ToLower(strings.TrimSpace(email))
	return idp.InvitationResult{
		InvitationPK:  newPK,
		EnrollmentURL: "https://auth.example.com/if/flow/budget-enrollment/?itoken=" + newPK + "&next=" + url.QueryEscape(nextURL),
		Reused:        false,
	}, nil
}

func (m *mockIDPAdmin) DeleteInvitation(_ context.Context, invitationPK string) error {
	m.mu.Lock()
	hook := m.onDeleteInvite
	m.onDeleteInvite = nil
	if m.deleteInviteErr != nil {
		err := m.deleteInviteErr
		m.mu.Unlock()
		return err
	}
	m.deletedInvitePKs = append(m.deletedInvitePKs, invitationPK)
	delete(m.liveInvitations, invitationPK)
	m.mu.Unlock()
	if hook != nil {
		hook(invitationPK)
	}
	return nil
}

func (m *mockIDPAdmin) SetUserActive(_ context.Context, userUUID uuid.UUID, active bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeCalls = append(m.activeCalls, struct {
		id     uuid.UUID
		active bool
	}{id: userUUID, active: active})
	return nil
}

func (m *mockIDPAdmin) DeleteUser(_ context.Context, userUUID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletedIDs = append(m.deletedIDs, userUUID)
	return nil
}

type mockPlatformInviteWF struct {
	started []uuid.UUID
}

func (m *mockPlatformInviteWF) Start(_ context.Context, invitationID uuid.UUID) (string, error) {
	m.started = append(m.started, invitationID)
	return "platform-invite-" + invitationID.String(), nil
}

func newTestVault(t *testing.T) crypto.Vault {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	v, err := crypto.NewAESGCMVault(key)
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}
	return v
}

func setupAdminRouter(h *admin.Handler, adminID uuid.UUID, adminEmail string) chi.Router {
	r := chi.NewRouter()
	admin.RegisterPublicRoutes(r, h)
	r.Group(func(adm chi.Router) {
		adm.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := middleware.WithUserContext(req.Context(), adminID, adminEmail, "Platform Admin", []string{"budget-admins"})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		admin.RegisterAdminRoutes(adm, h)
	})
	return r
}

func TestPlatformInvitesAndSignupRedemption(t *testing.T) {
	adminPool, appPool := openAdminTestPools(t)
	ctx := context.Background()

	adminID := uuid.New()
	adminEmail := "admin-" + adminID.String()[:8] + "@example.com"
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Platform Admin', TRUE)
	`, adminID, adminEmail); err != nil {
		t.Fatalf("seed admin user: %v", err)
	}

	var createdUserIDs []uuid.UUID
	var createdInviteIDs []uuid.UUID
	t.Cleanup(func() {
		bg := context.Background()
		for _, id := range createdInviteIDs {
			_, _ = adminPool.Exec(bg, "DELETE FROM platform_invitations WHERE id = $1", id)
		}
		for _, uid := range createdUserIDs {
			_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", uid)
		}
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", adminID)
	})

	idpMock := &mockIDPAdmin{
		existingEmails: map[string]bool{"duplicate@example.com": true},
	}
	wfMock := &mockPlatformInviteWF{}
	h := admin.NewHandler(appPool, newTestVault(t), idpMock, wfMock, nil, nil, "https://budget.example.com")
	router := setupAdminRouter(h, adminID, adminEmail)

	// 1. Admin creates an invite with optional email -> dispatches workflow and returns invite_url
	reqBody, _ := json.Marshal(map[string]any{
		"label":            "For Mike",
		"expires_in_hours": 168,
		"email":            "mike@example.com",
	})
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/invitations", bytes.NewReader(reqBody))
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("CreateInvitation = %d: %s", createRec.Code, createRec.Body.String())
	}

	var created admin.PlatformInvitationDTO
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	createdInviteIDs = append(createdInviteIDs, created.ID)

	if !created.EmailDispatched || len(wfMock.started) != 1 || wfMock.started[0] != created.ID {
		t.Fatalf("expected email workflow started for %s, got dispatched=%v started=%v", created.ID, created.EmailDispatched, wfMock.started)
	}
	parsedURL, err := url.Parse(created.InviteURL)
	if err != nil {
		t.Fatalf("parse invite url: %v", err)
	}
	rawToken := parsedURL.Query().Get("invite")
	if rawToken == "" {
		t.Fatalf("missing invite query param in %q", created.InviteURL)
	}

	// 2. Public validate returns valid + prefilled email
	valReq := httptest.NewRequest(http.MethodGet, "/api/v1/signup/validate?invite="+url.QueryEscape(rawToken), nil)
	valRec := httptest.NewRecorder()
	router.ServeHTTP(valRec, valReq)
	if valRec.Code != http.StatusOK {
		t.Fatalf("ValidateSignupInvite = %d: %s", valRec.Code, valRec.Body.String())
	}
	var valBody map[string]any
	_ = json.Unmarshal(valRec.Body.Bytes(), &valBody)
	if valBody["valid"] != true || valBody["email"] != "mike@example.com" {
		t.Fatalf("unexpected validate body: %+v", valBody)
	}

	// 3. Mismatched email against pre-set recipient_email returns 403 WITHOUT consuming token
	mismatchBody, _ := json.Marshal(map[string]string{
		"token": rawToken,
		"email": "someoneelse@example.com",
	})
	mismatchReq := httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(mismatchBody))
	mismatchRec := httptest.NewRecorder()
	router.ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusForbidden {
		t.Fatalf("mismatched email status = %d, want 403: %s", mismatchRec.Code, mismatchRec.Body.String())
	}

	// 4. Existing email in Authentik returns 409 on open invite
	openBody, _ := json.Marshal(map[string]any{"label": "Open"})
	openCreateRec := httptest.NewRecorder()
	router.ServeHTTP(openCreateRec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/invitations", bytes.NewReader(openBody)))
	var openCreated admin.PlatformInvitationDTO
	_ = json.Unmarshal(openCreateRec.Body.Bytes(), &openCreated)
	createdInviteIDs = append(createdInviteIDs, openCreated.ID)
	openURL, _ := url.Parse(openCreated.InviteURL)
	openToken := openURL.Query().Get("invite")

	dupBody, _ := json.Marshal(map[string]string{
		"token": openToken,
		"email": "duplicate@example.com",
	})
	dupRec := httptest.NewRecorder()
	router.ServeHTTP(dupRec, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(dupBody)))
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("existing Authentik email status = %d, want 409: %s", dupRec.Code, dupRec.Body.String())
	}

	// 5. Redeem persists authentik_invitation_pk + enrolling_email, keeps status=ACTIVE, and returns enrollment URL
	redeemBody, _ := json.Marshal(map[string]string{
		"token": rawToken,
		"email": "mike@example.com",
	})
	redeemRec := httptest.NewRecorder()
	router.ServeHTTP(redeemRec, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(redeemBody)))
	if redeemRec.Code != http.StatusOK {
		t.Fatalf("redeem status = %d, want 200: %s", redeemRec.Code, redeemRec.Body.String())
	}
	var redeemResp map[string]string
	_ = json.Unmarshal(redeemRec.Body.Bytes(), &redeemResp)
	if !strings.Contains(redeemResp["setup_url"], "/if/flow/budget-enrollment/?itoken=") {
		t.Fatalf("unexpected setup_url: %q", redeemResp["setup_url"])
	}

	var storedStatus, storedAKPK, storedEmail string
	if err := adminPool.QueryRow(ctx, `
		SELECT status::text, COALESCE(authentik_invitation_pk, ''), COALESCE(enrolling_email, '')
		FROM platform_invitations WHERE id = $1
	`, created.ID).Scan(&storedStatus, &storedAKPK, &storedEmail); err != nil {
		t.Fatalf("query invitation after redeem: %v", err)
	}
	if storedStatus != "ACTIVE" || storedAKPK == "" || storedEmail != "mike@example.com" {
		t.Fatalf("unexpected stored invite state: status=%q pk=%q email=%q", storedStatus, storedAKPK, storedEmail)
	}

	// Retrying reuses the existing Authentik invitation PK.
	retryRec := httptest.NewRecorder()
	router.ServeHTTP(retryRec, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(redeemBody)))
	if retryRec.Code != http.StatusOK {
		t.Fatalf("retry redeem status = %d, want 200: %s", retryRec.Code, retryRec.Body.String())
	}
	var retryAKPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM platform_invitations WHERE id = $1`, created.ID).Scan(&retryAKPK)
	if retryAKPK != storedAKPK {
		t.Fatalf("expected reused pk %q, got %q", storedAKPK, retryAKPK)
	}

	// Simulating admin deletion in Authentik (missing pk -> remint) replaces stored PK gracefully.
	_ = idpMock.DeleteInvitation(ctx, storedAKPK)
	remintRec := httptest.NewRecorder()
	router.ServeHTTP(remintRec, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(redeemBody)))
	if remintRec.Code != http.StatusOK {
		t.Fatalf("remint redeem status = %d, want 200: %s", remintRec.Code, remintRec.Body.String())
	}
	var remintedAKPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM platform_invitations WHERE id = $1`, created.ID).Scan(&remintedAKPK)
	if remintedAKPK == "" || remintedAKPK == storedAKPK {
		t.Fatalf("expected new pk after deletion, old=%q new=%q", storedAKPK, remintedAKPK)
	}

	// 6. Open single-use invite locks enrolling_email on first redeem; a second email is rejected with 409
	// even if the first Authentik invitation was consumed/deleted.
	claimBodyA, _ := json.Marshal(map[string]string{
		"token": openToken,
		"email": "alice@example.com",
	})
	claimRecA := httptest.NewRecorder()
	router.ServeHTTP(claimRecA, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(claimBodyA)))
	if claimRecA.Code != http.StatusOK {
		t.Fatalf("open claim A = %d, want 200: %s", claimRecA.Code, claimRecA.Body.String())
	}
	var openAKPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM platform_invitations WHERE id = $1`, openCreated.ID).Scan(&openAKPK)
	_ = idpMock.DeleteInvitation(ctx, openAKPK) // simulate consumption/deletion in Authentik

	claimBodyB, _ := json.Marshal(map[string]string{
		"token": openToken,
		"email": "bob@example.com",
	})
	claimRecB := httptest.NewRecorder()
	router.ServeHTTP(claimRecB, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(claimBodyB)))
	if claimRecB.Code != http.StatusConflict {
		t.Fatalf("open claim B after A claimed = %d, want 409: %s", claimRecB.Code, claimRecB.Body.String())
	}
	var openEmailAfter string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(enrolling_email, '') FROM platform_invitations WHERE id = $1`, openCreated.ID).Scan(&openEmailAfter)
	if openEmailAfter != "alice@example.com" {
		t.Fatalf("expected enrolling_email locked to alice@example.com, got %q", openEmailAfter)
	}

	// 7. Revoking an active invite deletes its Authentik invitation PK and clears the column.
	revRec := httptest.NewRecorder()
	router.ServeHTTP(revRec, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/invitations/"+created.ID.String(), nil))
	if revRec.Code != http.StatusNoContent {
		t.Fatalf("revoke active = %d, want 204: %s", revRec.Code, revRec.Body.String())
	}
	var afterRevPK string
	_ = adminPool.QueryRow(ctx, `SELECT COALESCE(authentik_invitation_pk, '') FROM platform_invitations WHERE id = $1`, created.ID).Scan(&afterRevPK)
	if afterRevPK != "" {
		t.Fatalf("expected authentik_invitation_pk cleared on revoke, got %q", afterRevPK)
	}
	if len(idpMock.deletedInvitePKs) == 0 || idpMock.deletedInvitePKs[len(idpMock.deletedInvitePKs)-1] != remintedAKPK {
		t.Fatalf("expected DeleteInvitation(%q) on revoke, got %v", remintedAKPK, idpMock.deletedInvitePKs)
	}

	// 8. TOCTOU: if invite transitions to REDEEMED while DeleteInvitation is in flight, Revoke returns 409 (not 204).
	raceBody, _ := json.Marshal(map[string]any{"label": "RaceRevoke", "email": "race@example.com"})
	raceCreate := httptest.NewRecorder()
	router.ServeHTTP(raceCreate, httptest.NewRequest(http.MethodPost, "/api/v1/admin/invitations", bytes.NewReader(raceBody)))
	var raceInv admin.PlatformInvitationDTO
	_ = json.Unmarshal(raceCreate.Body.Bytes(), &raceInv)
	createdInviteIDs = append(createdInviteIDs, raceInv.ID)
	raceURL, _ := url.Parse(raceInv.InviteURL)
	raceTok := raceURL.Query().Get("invite")
	raceRedeem, _ := json.Marshal(map[string]string{"token": raceTok, "email": "race@example.com"})
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(raceRedeem)))
	if rr.Code != http.StatusOK {
		t.Fatalf("race redeem = %d: %s", rr.Code, rr.Body.String())
	}
	idpMock.onDeleteInvite = func(_ string) {
		_, _ = adminPool.Exec(ctx, `UPDATE platform_invitations SET status = 'REDEEMED' WHERE id = $1`, raceInv.ID)
	}
	raceRevRec := httptest.NewRecorder()
	router.ServeHTTP(raceRevRec, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/invitations/"+raceInv.ID.String(), nil))
	if raceRevRec.Code != http.StatusConflict {
		t.Fatalf("revoke racing with REDEEMED = %d, want 409: %s", raceRevRec.Code, raceRevRec.Body.String())
	}

	// 9. TOCTOU: if a new authentik_invitation_pk is minted while DeleteInvitation is in flight, CAS retries and deletes the new PK too.
	race2Body, _ := json.Marshal(map[string]any{"label": "RaceRevokePK", "email": "race2@example.com"})
	race2Create := httptest.NewRecorder()
	router.ServeHTTP(race2Create, httptest.NewRequest(http.MethodPost, "/api/v1/admin/invitations", bytes.NewReader(race2Body)))
	var race2Inv admin.PlatformInvitationDTO
	_ = json.Unmarshal(race2Create.Body.Bytes(), &race2Inv)
	createdInviteIDs = append(createdInviteIDs, race2Inv.ID)
	race2URL, _ := url.Parse(race2Inv.InviteURL)
	race2Tok := race2URL.Query().Get("invite")
	race2Redeem, _ := json.Marshal(map[string]string{"token": race2Tok, "email": "race2@example.com"})
	rr2 := httptest.NewRecorder()
	router.ServeHTTP(rr2, httptest.NewRequest(http.MethodPost, "/api/v1/signup/redeem", bytes.NewReader(race2Redeem)))
	if rr2.Code != http.StatusOK {
		t.Fatalf("race2 redeem = %d: %s", rr2.Code, rr2.Body.String())
	}
	idpMock.onDeleteInvite = func(_ string) {
		_, _ = adminPool.Exec(ctx, `UPDATE platform_invitations SET authentik_invitation_pk = 'ak-concurrent-new' WHERE id = $1`, race2Inv.ID)
	}
	race2RevRec := httptest.NewRecorder()
	router.ServeHTTP(race2RevRec, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/invitations/"+race2Inv.ID.String(), nil))
	if race2RevRec.Code != http.StatusNoContent {
		t.Fatalf("revoke racing with new pk = %d, want 204: %s", race2RevRec.Code, race2RevRec.Body.String())
	}
	foundConcurrent := false
	for _, pk := range idpMock.deletedInvitePKs {
		if pk == "ak-concurrent-new" {
			foundConcurrent = true
			break
		}
	}
	if !foundConcurrent {
		t.Fatalf("expected CAS loop to delete concurrently minted pk 'ak-concurrent-new', got %v", idpMock.deletedInvitePKs)
	}
}

func TestAdminUserLifecycleAndWorkspaceOversight(t *testing.T) {
	adminPool, appPool := openAdminTestPools(t)
	ctx := context.Background()

	adminID := uuid.New()
	friendID := uuid.New()
	friendWS := uuid.New()
	adminEmail := "admin-lc-" + adminID.String()[:8] + "@example.com"
	friendEmail := "friend-lc-" + friendID.String()[:8] + "@example.com"

	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Admin', TRUE), ($3, $4, 'Friend', TRUE)
	`, adminID, adminEmail, friendID, friendEmail)
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspaces (id, name, is_demo, owner_user_id)
		VALUES ($1, 'Friend Budget', FALSE, $2)
	`, friendWS, friendID)
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner')
	`, friendWS, friendID)
	if err != nil {
		t.Fatalf("seed member: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", friendWS)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id IN ($1, $2)", adminID, friendID)
	})

	idpMock := &mockIDPAdmin{}
	h := admin.NewHandler(appPool, newTestVault(t), idpMock, nil, nil, nil, "https://budget.example.com")
	router := setupAdminRouter(h, adminID, adminEmail)

	// 1. Self-disable & self-delete guards return 400
	disableSelfBody, _ := json.Marshal(map[string]bool{"is_active": false})
	selfDisRec := httptest.NewRecorder()
	router.ServeHTTP(selfDisRec, httptest.NewRequest(http.MethodPatch, "/api/v1/admin/users/"+adminID.String()+"/status", bytes.NewReader(disableSelfBody)))
	if selfDisRec.Code != http.StatusBadRequest {
		t.Fatalf("self-disable = %d, want 400", selfDisRec.Code)
	}

	selfDelRec := httptest.NewRecorder()
	router.ServeHTTP(selfDelRec, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/users/"+adminID.String(), nil))
	if selfDelRec.Code != http.StatusBadRequest {
		t.Fatalf("self-delete = %d, want 400", selfDelRec.Code)
	}

	// 2. Disable friend syncs to Authentik & platform_users
	disRec := httptest.NewRecorder()
	router.ServeHTTP(disRec, httptest.NewRequest(http.MethodPatch, "/api/v1/admin/users/"+friendID.String()+"/status", bytes.NewReader(disableSelfBody)))
	if disRec.Code != http.StatusOK {
		t.Fatalf("disable friend = %d: %s", disRec.Code, disRec.Body.String())
	}
	var isActive bool
	_ = adminPool.QueryRow(ctx, "SELECT is_active FROM platform_users WHERE user_id = $1", friendID).Scan(&isActive)
	if isActive {
		t.Fatal("expected friend is_active = false in DB")
	}
	if len(idpMock.activeCalls) != 1 || idpMock.activeCalls[0].id != friendID || idpMock.activeCalls[0].active {
		t.Fatalf("unexpected IDP active calls: %+v", idpMock.activeCalls)
	}

	// 3. ListWorkspaces exposes metadata including owner email
	wsRec := httptest.NewRecorder()
	router.ServeHTTP(wsRec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/workspaces", nil))
	if wsRec.Code != http.StatusOK {
		t.Fatalf("ListWorkspaces = %d: %s", wsRec.Code, wsRec.Body.String())
	}
	var wsList []admin.AdminWorkspaceOverviewDTO
	_ = json.Unmarshal(wsRec.Body.Bytes(), &wsList)
	found := false
	for _, w := range wsList {
		if w.WorkspaceID == friendWS && w.OwnerEmail == friendEmail && w.SimpleFINStatus == "NOT_CONFIGURED" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected friend workspace metadata in %+v", wsList)
	}

	// 4. Delete friend deletes in Authentik and cascades sole-owned workspace
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/users/"+friendID.String(), nil))
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DeleteUser = %d: %s", delRec.Code, delRec.Body.String())
	}
	if len(idpMock.deletedIDs) != 1 || idpMock.deletedIDs[0] != friendID {
		t.Fatalf("unexpected IDP deletedIDs: %+v", idpMock.deletedIDs)
	}
	var wsExists bool
	_ = adminPool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)", friendWS).Scan(&wsExists)
	if wsExists {
		t.Fatal("expected friend's sole-owned workspace to be deleted on user deletion")
	}
}
