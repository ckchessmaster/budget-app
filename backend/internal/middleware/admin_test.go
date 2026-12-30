package middleware_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type adminClaimsMockVerifier struct {
	claims map[string]middleware.TokenClaims
}

func (m *adminClaimsMockVerifier) Verify(ctx context.Context, rawToken string) (string, error) {
	c, err := m.VerifyClaims(ctx, rawToken)
	return c.Subject, err
}

func (m *adminClaimsMockVerifier) VerifyClaims(_ context.Context, rawToken string) (middleware.TokenClaims, error) {
	c, ok := m.claims[rawToken]
	if !ok {
		return middleware.TokenClaims{}, middleware.ErrInvalidToken
	}
	return c, nil
}

func TestRequirePlatformAdmin(t *testing.T) {
	adminID := uuid.New()
	memberID := uuid.New()

	verifier := &adminClaimsMockVerifier{
		claims: map[string]middleware.TokenClaims{
			"admin-token": {
				Subject: adminID.String(),
				Email:   "chris@example.com",
				Name:    "Chris",
				Groups:  []string{"users", "budget-admins"},
			},
			"member-token": {
				Subject: memberID.String(),
				Email:   "mike@example.com",
				Name:    "Mike",
				Groups:  []string{"users"},
			},
			"dex-admin-token": {
				Subject: adminID.String(),
				Email:   "admin@dev.local",
				Name:    "Local Admin",
				Groups:  nil,
			},
		},
	}

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	cfg := middleware.PlatformAdminConfig{
		AdminGroup:  "budget-admins",
		AdminEmails: []string{"admin@dev.local"},
	}

	chain := middleware.AuthMiddleware(verifier)(
		middleware.RequirePlatformAdmin(nil, cfg)(okHandler),
	)

	t.Run("valid JWT with budget-admins passes", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer admin-token")
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("valid JWT without budget-admins gets 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer member-token")
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("local dex admin email fallback passes when configured", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		req.Header.Set("Authorization", "Bearer dex-admin-token")
		rec := httptest.NewRecorder()
		chain.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("disabled user in platform_users gets 403 account_disabled", func(t *testing.T) {
		dbURL := os.Getenv("TEST_DATABASE_URL")
		if dbURL == "" {
			dbURL = os.Getenv("DATABASE_URL")
		}
		if dbURL == "" {
			t.Skip("DATABASE_URL / TEST_DATABASE_URL not set; skipping DB disabled-user middleware check")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		pool, err := pgxpool.New(ctx, dbURL)
		if err != nil {
			t.Fatalf("connect db: %v", err)
		}
		defer pool.Close()

		defer func() {
			_, _ = pool.Exec(context.Background(), "DELETE FROM platform_users WHERE user_id IN ($1, $2)", adminID, memberID)
		}()

		dbChain := middleware.AuthMiddleware(verifier)(
			middleware.EnsureActivePlatformUser(pool)(
				middleware.RequirePlatformAdmin(pool, cfg)(okHandler),
			),
		)

		// First request auto-upserts adminID as active
		req1 := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		req1.Header.Set("Authorization", "Bearer admin-token")
		rec1 := httptest.NewRecorder()
		dbChain.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("initial request status = %d, want 200: %s", rec1.Code, rec1.Body.String())
		}

		// Disable user in platform_users
		if _, err := pool.Exec(ctx, "UPDATE platform_users SET is_active = FALSE WHERE user_id = $1", adminID); err != nil {
			t.Fatalf("disable user: %v", err)
		}

		req2 := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		req2.Header.Set("Authorization", "Bearer admin-token")
		rec2 := httptest.NewRecorder()
		dbChain.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusForbidden {
			t.Fatalf("disabled user status = %d, want 403: %s", rec2.Code, rec2.Body.String())
		}
		var body map[string]string
		_ = json.Unmarshal(rec2.Body.Bytes(), &body)
		if body["error"] != "account_disabled" {
			t.Fatalf("error = %q, want account_disabled", body["error"])
		}
	})
}

func TestEnsureActivePlatformUser_ReadFirst(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if dbURL == "" {
		t.Skip("DATABASE_URL / TEST_DATABASE_URL not set; skipping DB EnsureActivePlatformUser test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	userID := uuid.New()
	defer func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM platform_users WHERE user_id = $1", userID)
	}()

	verifier := &adminClaimsMockVerifier{
		claims: map[string]middleware.TokenClaims{
			"user-v1": {
				Subject: userID.String(),
				Email:   "readfirst@example.com",
				Name:    "Read First",
			},
			"user-v2": {
				Subject: userID.String(),
				Email:   "readfirst-updated@example.com",
				Name:    "Read First Updated",
			},
		},
	}

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	chain := middleware.AuthMiddleware(verifier)(middleware.EnsureActivePlatformUser(pool)(okHandler))

	// 1. First request inserts the user.
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req1.Header.Set("Authorization", "Bearer user-v1")
	rec1 := httptest.NewRecorder()
	chain.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("initial status = %d, want 200: %s", rec1.Code, rec1.Body.String())
	}

	var firstLogin time.Time
	if err := pool.QueryRow(ctx, "SELECT last_login_at FROM platform_users WHERE user_id = $1", userID).Scan(&firstLogin); err != nil {
		t.Fatalf("query first login: %v", err)
	}

	// 2. Subsequent hot-path request within 5m skips the write path (last_login_at unchanged).
	time.Sleep(15 * time.Millisecond)
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req2.Header.Set("Authorization", "Bearer user-v1")
	rec2 := httptest.NewRecorder()
	chain.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("hot-path status = %d, want 200: %s", rec2.Code, rec2.Body.String())
	}
	var secondLogin time.Time
	if err := pool.QueryRow(ctx, "SELECT last_login_at FROM platform_users WHERE user_id = $1", userID).Scan(&secondLogin); err != nil {
		t.Fatalf("query second login: %v", err)
	}
	if !secondLogin.Equal(firstLogin) {
		t.Fatalf("expected hot-path read-only SELECT to preserve last_login_at (%v), got %v", firstLogin, secondLogin)
	}

	// 3. Profile change triggers upsert.
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req3.Header.Set("Authorization", "Bearer user-v2")
	rec3 := httptest.NewRecorder()
	chain.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("profile-update status = %d, want 200: %s", rec3.Code, rec3.Body.String())
	}
	var gotEmail, gotName string
	if err := pool.QueryRow(ctx, "SELECT email, display_name FROM platform_users WHERE user_id = $1", userID).Scan(&gotEmail, &gotName); err != nil {
		t.Fatalf("query updated profile: %v", err)
	}
	if gotEmail != "readfirst-updated@example.com" || gotName != "Read First Updated" {
		t.Fatalf("got (%q, %q), want updated email & name", gotEmail, gotName)
	}

	// 4. Stale last_login_at (>5m) refreshes last_login_at.
	stale := time.Now().UTC().Add(-6 * time.Minute)
	if _, err := pool.Exec(ctx, "UPDATE platform_users SET last_login_at = $2 WHERE user_id = $1", userID, stale); err != nil {
		t.Fatalf("backdate last_login_at: %v", err)
	}
	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req4.Header.Set("Authorization", "Bearer user-v2")
	rec4 := httptest.NewRecorder()
	chain.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("stale-refresh status = %d, want 200: %s", rec4.Code, rec4.Body.String())
	}
	var refreshedLogin time.Time
	if err := pool.QueryRow(ctx, "SELECT last_login_at FROM platform_users WHERE user_id = $1", userID).Scan(&refreshedLogin); err != nil {
		t.Fatalf("query refreshed login: %v", err)
	}
	if !refreshedLogin.After(stale.Add(time.Minute)) {
		t.Fatalf("expected refreshed last_login_at after %v, got %v", stale, refreshedLogin)
	}

	// 5. Disabled user immediately receives 403 account_disabled.
	if _, err := pool.Exec(ctx, "UPDATE platform_users SET is_active = FALSE WHERE user_id = $1", userID); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	req5 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req5.Header.Set("Authorization", "Bearer user-v2")
	rec5 := httptest.NewRecorder()
	chain.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusForbidden {
		t.Fatalf("disabled user status = %d, want 403: %s", rec5.Code, rec5.Body.String())
	}
}

func TestEnsureActivePlatformUser_MarksMatchingInviteRedeemed(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	userID := uuid.New()
	invID := uuid.New()
	email := "enroll-" + userID.String()[:8] + "@example.com"
	tokenHash := "hash-" + userID.String()

	if err := db.WithPlatformAdminTx(ctx, pool, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, `
			INSERT INTO platform_invitations (id, label, recipient_email, token_hash, status, expires_at, enrolling_email, authentik_invitation_pk)
			VALUES ($1, 'Test Enroll', $2, $3, 'ACTIVE', NOW() + INTERVAL '1 day', $2, 'ak-test-pk')
		`, invID, email, tokenHash)
		return execErr
	}); err != nil {
		t.Fatalf("seed invite: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_ = db.WithPlatformAdminTx(bg, pool, func(tx pgx.Tx) error {
			_, _ = tx.Exec(bg, "DELETE FROM platform_invitations WHERE id = $1", invID)
			return nil
		})
		_, _ = pool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", userID)
	})

	verifier := &adminClaimsMockVerifier{
		claims: map[string]middleware.TokenClaims{
			"new-user": {Subject: userID.String(), Email: email, Name: "New User"},
		},
	}
	chain := middleware.AuthMiddleware(verifier)(middleware.EnsureActivePlatformUser(pool)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer new-user")
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first login = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var status string
	var redeemedBy *uuid.UUID
	if err := db.WithPlatformAdminTx(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT status::text, redeemed_by_user_id FROM platform_invitations WHERE id = $1
		`, invID).Scan(&status, &redeemedBy)
	}); err != nil {
		t.Fatalf("query invite: %v", err)
	}
	if status != "REDEEMED" || redeemedBy == nil || *redeemedBy != userID {
		t.Fatalf("got status=%q redeemed_by=%v, want REDEEMED and %s", status, redeemedBy, userID)
	}
}
