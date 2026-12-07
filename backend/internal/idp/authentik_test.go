package idp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAuthentikProvisioner_ExistingUser(t *testing.T) {
	existingUUID := uuid.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ak_secret" {
			t.Fatalf("missing bearer token: %q", r.Header.Get("Authorization"))
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/" {
			if got := r.URL.Query().Get("email"); got != "Jane@Example.com" {
				t.Fatalf("query email = %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{"pk": 42, "uuid": existingUUID.String(), "email": "jane@example.com", "name": "Jane Kingdon"},
				},
			})
			return
		}
		t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()

	p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
	got, err := p.EnsureUser(context.Background(), "Jane@Example.com", "Jane")
	if err != nil {
		t.Fatalf("EnsureUser failed: %v", err)
	}
	if got.UserUUID != existingUUID || got.IsNewUser || got.PasswordSetupURL != "" {
		t.Fatalf("unexpected result: %+v", got)
	}
	if got.DisplayName != "Jane Kingdon" {
		t.Fatalf("DisplayName = %q, want Jane Kingdon", got.DisplayName)
	}
}

func TestAuthentikProvisioner_NewUserAndRecoveryLink(t *testing.T) {
	createdUUID := uuid.New()
	var createdPayload map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
			_ = json.NewDecoder(r.Body).Decode(&createdPayload)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"pk":   77,
				"uuid": createdUUID.String(),
				"name": "Jane Kingdon",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/77/recovery/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"link": "https://authentik.example.com/recovery/token-xyz",
			})
		default:
			t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
	got, err := p.EnsureUser(context.Background(), "jane@example.com", "Jane Kingdon")
	if err != nil {
		t.Fatalf("EnsureUser failed: %v", err)
	}
	if !got.IsNewUser || got.UserUUID != createdUUID {
		t.Fatalf("unexpected user result: %+v", got)
	}
	if got.PasswordSetupURL != "https://authentik.example.com/recovery/token-xyz" {
		t.Fatalf("PasswordSetupURL = %q", got.PasswordSetupURL)
	}
	if createdPayload["type"] != "internal" || createdPayload["is_active"] != true {
		t.Fatalf("unexpected create payload: %+v", createdPayload)
	}
}

func TestAuthentikProvisioner_Errors(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte("error"))
		}))
		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		_, err := p.EnsureUser(context.Background(), "jane@example.com", "Jane")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "HTTP") {
			t.Fatalf("code %d: expected HTTP error, got %v", code, err)
		}
	}
}

func TestNoopIdentityProvisioner(t *testing.T) {
	p := &NoopIdentityProvisioner{}
	u1, err := p.EnsureUser(context.Background(), "member@dev.local", "Dev Member")
	if err != nil {
		t.Fatalf("EnsureUser failed: %v", err)
	}
	if u1.UserUUID.String() != "00000000-0000-0000-0000-000000000002" || u1.IsNewUser {
		t.Fatalf("unexpected dev member: %+v", u1)
	}

	u2, err := p.EnsureUser(context.Background(), "custom@example.com", "")
	if err != nil {
		t.Fatalf("EnsureUser failed: %v", err)
	}
	u2b, _ := p.EnsureUser(context.Background(), "CUSTOM@example.com", "")
	if u2.UserUUID == uuid.Nil || u2.UserUUID != u2b.UserUUID {
		t.Fatalf("expected deterministic UUID for case-insensitive email, got %s vs %s", u2.UserUUID, u2b.UserUUID)
	}
}

func TestAuthentikProvisioner_PlatformLifecycle(t *testing.T) {
	t.Run("CreateUserAndRecoveryLink creates user with username", func(t *testing.T) {
		userUUID := uuid.New()
		var createdBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewDecoder(r.Body).Decode(&createdBody)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 91, "uuid": userUUID.String()})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/91/recovery/":
				_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://auth.example.com/rec/abc"})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		gotID, setupURL, err := p.CreateUserAndRecoveryLink(context.Background(), "mike@example.com", "Mike", "mike")
		if err != nil {
			t.Fatalf("CreateUserAndRecoveryLink failed: %v", err)
		}
		if gotID != userUUID || setupURL != "https://auth.example.com/rec/abc" {
			t.Fatalf("got (%s, %q)", gotID, setupURL)
		}
		if createdBody["username"] != "mike" || createdBody["email"] != "mike@example.com" || createdBody["name"] != "Mike" {
			t.Fatalf("unexpected create payload: %+v", createdBody)
		}
	})

	t.Run("CreateUserAndRecoveryLink maps duplicate email and username", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("email") == "taken@example.com" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"email": "taken@example.com"}},
				})
				return
			}
			if r.URL.Query().Get("username") == "takenuser" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"username": "takenuser"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		if _, _, err := p.CreateUserAndRecoveryLink(context.Background(), "taken@example.com", "A", "a"); !errors.Is(err, ErrEmailAlreadyExists) {
			t.Fatalf("expected ErrEmailAlreadyExists, got %v", err)
		}
		if _, _, err := p.CreateUserAndRecoveryLink(context.Background(), "free@example.com", "A", "takenuser"); !errors.Is(err, ErrUsernameAlreadyExists) {
			t.Fatalf("expected ErrUsernameAlreadyExists, got %v", err)
		}
	})

	t.Run("SetUserActive disables and revokes sessions", func(t *testing.T) {
		userUUID := uuid.New()
		var patchedActive any
		var deletedSession bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": 55, "uuid": userUUID.String()}},
				})
			case r.Method == http.MethodPatch && r.URL.Path == "/api/v3/core/users/55/":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				patchedActive = body["is_active"]
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 55})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/authenticated_sessions/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"uuid": "sess-1"}},
				})
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/core/authenticated_sessions/sess-1/":
				deletedSession = true
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		if err := p.SetUserActive(context.Background(), userUUID, false); err != nil {
			t.Fatalf("SetUserActive(false) failed: %v", err)
		}
		if patchedActive != false || !deletedSession {
			t.Fatalf("patchedActive=%v deletedSession=%v", patchedActive, deletedSession)
		}
	})

	t.Run("DeleteUser is idempotent on 404 and fails closed on 500", func(t *testing.T) {
		userUUID := uuid.New()
		mode := "missing"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode {
			case "missing":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case "delete_ok":
				if r.Method == http.MethodGet {
					_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"pk": 12, "uuid": userUUID.String()}}})
					return
				}
				w.WriteHeader(http.StatusNoContent)
			case "server_error":
				w.WriteHeader(http.StatusInternalServerError)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		if err := p.DeleteUser(context.Background(), userUUID); err != nil {
			t.Fatalf("expected nil on missing user, got %v", err)
		}
		mode = "delete_ok"
		if err := p.DeleteUser(context.Background(), userUUID); err != nil {
			t.Fatalf("expected nil on delete_ok, got %v", err)
		}
		mode = "server_error"
		if err := p.DeleteUser(context.Background(), userUUID); err == nil {
			t.Fatal("expected error when Authentik returns 500")
		}
	})

	t.Run("CreateUserAndRecoveryLink assigns default group by name and appends recovery app param", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var createdBody map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				if got := r.URL.Query().Get("name"); got != "budget-users" {
					t.Fatalf("group query = %q, want budget-users", got)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewDecoder(r.Body).Decode(&createdBody)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pk":     105,
					"uuid":   userUUID.String(),
					"groups": []string{groupUUID},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/105/recovery/":
				_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://auth.example.com/if/flow/recovery/?itoken=xyz"})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		p.DefaultGroup = "budget-users"
		p.RecoveryApp = "budget"

		gotID, setupURL, err := p.CreateUserAndRecoveryLink(context.Background(), "friend@example.com", "Friend", "friend")
		if err != nil {
			t.Fatalf("CreateUserAndRecoveryLink failed: %v", err)
		}
		if gotID != userUUID {
			t.Fatalf("got uuid %s, want %s", gotID, userUUID)
		}
		if setupURL != "https://auth.example.com/if/flow/recovery/?app=budget&itoken=xyz" {
			t.Fatalf("setupURL = %q", setupURL)
		}
		groups, ok := createdBody["groups"].([]any)
		if !ok || len(groups) != 1 || groups[0] != groupUUID {
			t.Fatalf("created groups = %#v, want [%s]", createdBody["groups"], groupUUID)
		}
	})

	t.Run("CreateUserAndRecoveryLink assigns default group by UUID without lookup", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var createdBody map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewDecoder(r.Body).Decode(&createdBody)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pk":     106,
					"uuid":   userUUID.String(),
					"groups": []string{groupUUID},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/106/recovery/":
				_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://auth.example.com/recovery/abc"})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		p.DefaultGroup = groupUUID

		_, _, err := p.CreateUserAndRecoveryLink(context.Background(), "friend2@example.com", "Friend 2", "friend2")
		if err != nil {
			t.Fatalf("CreateUserAndRecoveryLink failed: %v", err)
		}
		groups, ok := createdBody["groups"].([]any)
		if !ok || len(groups) != 1 || groups[0] != groupUUID {
			t.Fatalf("created groups = %#v, want [%s]", createdBody["groups"], groupUUID)
		}
	})

	t.Run("CreateUserAndRecoveryLink rolls back created user when recovery fails", func(t *testing.T) {
		userUUID := uuid.New()
		var deletedUser bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 107, "uuid": userUUID.String()})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/107/recovery/":
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"detail":"You do not have permission to perform this action."}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/core/users/107/":
				deletedUser = true
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		_, _, err := p.CreateUserAndRecoveryLink(context.Background(), "fail@example.com", "Fail", "failuser")
		if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
			t.Fatalf("expected HTTP 403 error, got %v", err)
		}
		if !deletedUser {
			t.Fatal("expected newly created Authentik user 107 to be rolled back on recovery failure")
		}
	})

	t.Run("CreateUserAndRecoveryLink falls back to add_user when create omits groups", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var addUserPK int
		var addUserCalled bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 108, "uuid": userUUID.String()})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/groups/"+groupUUID+"/add_user/":
				addUserCalled = true
				var body struct {
					PK int `json:"pk"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				addUserPK = body.PK
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/108/recovery/":
				_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://auth.example.com/recovery/fallback"})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		p.DefaultGroup = "budget-users"

		gotID, setupURL, err := p.CreateUserAndRecoveryLink(context.Background(), "fallback@example.com", "Fallback", "fallback")
		if err != nil {
			t.Fatalf("CreateUserAndRecoveryLink failed: %v", err)
		}
		if gotID != userUUID || setupURL != "https://auth.example.com/recovery/fallback" {
			t.Fatalf("got (%s, %q)", gotID, setupURL)
		}
		if !addUserCalled || addUserPK != 108 {
			t.Fatalf("expected add_user with pk=108, got called=%v pk=%d", addUserCalled, addUserPK)
		}
	})

	t.Run("CreateUserAndRecoveryLink rolls back created user when add_user fails", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var deletedUser bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 109, "uuid": userUUID.String()})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/groups/"+groupUUID+"/add_user/":
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"detail":"missing add_user_to_group permission"}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/core/users/109/":
				deletedUser = true
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		p.DefaultGroup = "budget-users"

		_, _, err := p.CreateUserAndRecoveryLink(context.Background(), "failgroup@example.com", "Fail Group", "failgroup")
		if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
			t.Fatalf("expected HTTP 403 error, got %v", err)
		}
		if !deletedUser {
			t.Fatal("expected newly created Authentik user 109 to be rolled back on add_user failure")
		}
	})

	t.Run("CreateUserAndRecoveryLink fails before creating user when default group is missing", func(t *testing.T) {
		var createCalled bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				createCalled = true
				w.WriteHeader(http.StatusCreated)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		p.DefaultGroup = "missing-group"

		_, _, err := p.CreateUserAndRecoveryLink(context.Background(), "nogrp@example.com", "No Grp", "nogrp")
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected missing group error, got %v", err)
		}
		if createCalled {
			t.Fatal("expected user creation not to run when default group lookup fails")
		}
	})
}

func TestAuthentikProvisioner_EnsureUserGroupEnforcement(t *testing.T) {
	t.Run("existing user without default group is added via add_user", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var addUserPK int
		var addUserCalled bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{
						{"pk": 42, "uuid": userUUID.String(), "email": "jane@example.com", "name": "Jane", "groups": []string{}},
					},
				})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/groups/"+groupUUID+"/add_user/":
				addUserCalled = true
				var body struct {
					PK int `json:"pk"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				addUserPK = body.PK
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		p.DefaultGroup = "budget-users"

		got, err := p.EnsureUser(context.Background(), "jane@example.com", "Jane")
		if err != nil {
			t.Fatalf("EnsureUser failed: %v", err)
		}
		if got.UserUUID != userUUID || got.IsNewUser {
			t.Fatalf("unexpected result: %+v", got)
		}
		if !addUserCalled || addUserPK != 42 {
			t.Fatalf("expected add_user with pk=42, got called=%v pk=%d", addUserCalled, addUserPK)
		}
	})

	t.Run("existing user already in default group skips add_user", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{
						{"pk": 43, "uuid": userUUID.String(), "email": "member@example.com", "name": "Member", "groups": []string{groupUUID}},
					},
				})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		p.DefaultGroup = "budget-users"

		got, err := p.EnsureUser(context.Background(), "member@example.com", "Member")
		if err != nil {
			t.Fatalf("EnsureUser failed: %v", err)
		}
		if got.UserUUID != userUUID || got.IsNewUser {
			t.Fatalf("unexpected result: %+v", got)
		}
	})

	t.Run("net-new user falls back to add_user when create omits groups", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var addUserCalled bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 88, "uuid": userUUID.String(), "name": "New Friend"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/groups/"+groupUUID+"/add_user/":
				addUserCalled = true
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/88/recovery/":
				_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://auth.example.com/recovery/new"})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		p.DefaultGroup = "budget-users"

		got, err := p.EnsureUser(context.Background(), "new@example.com", "New Friend")
		if err != nil {
			t.Fatalf("EnsureUser failed: %v", err)
		}
		if !got.IsNewUser || got.UserUUID != userUUID || !addUserCalled {
			t.Fatalf("unexpected result=%+v addUserCalled=%v", got, addUserCalled)
		}
	})

	t.Run("net-new user rolls back created user when add_user fails", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var deletedUser bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/groups/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"pk": groupUUID, "name": "budget-users"}},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/users/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": 89, "uuid": userUUID.String(), "name": "Fail"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/core/groups/"+groupUUID+"/add_user/":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("boom"))
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/core/users/89/":
				deletedUser = true
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		p.DefaultGroup = "budget-users"

		_, err := p.EnsureUser(context.Background(), "fail@example.com", "Fail")
		if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("expected HTTP 500 error, got %v", err)
		}
		if !deletedUser {
			t.Fatal("expected newly created Authentik user 89 to be rolled back on add_user failure")
		}
	})
}

func TestDefaultGroupFromEnv(t *testing.T) {
	restoreEnv := func(key string) {
		orig, had := os.LookupEnv(key)
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(key, orig)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}

	t.Run("unset defaults to budget-users", func(t *testing.T) {
		restoreEnv("AUTHENTIK_DEFAULT_GROUP")
		_ = os.Unsetenv("AUTHENTIK_DEFAULT_GROUP")
		t.Setenv("AUTHENTIK_API_TOKEN", "tok")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")

		prov := NewProvisionerFromEnv().(*AuthentikProvisioner)
		if prov.DefaultGroup != DefaultAuthentikGroup {
			t.Fatalf("Provisioner DefaultGroup = %q, want %q", prov.DefaultGroup, DefaultAuthentikGroup)
		}
		adm := NewPlatformAdminFromEnv("https://app.example.com").(*AuthentikProvisioner)
		if adm.DefaultGroup != DefaultAuthentikGroup {
			t.Fatalf("PlatformAdmin DefaultGroup = %q, want %q", adm.DefaultGroup, DefaultAuthentikGroup)
		}
	})

	t.Run("explicit custom group is preserved", func(t *testing.T) {
		t.Setenv("AUTHENTIK_API_TOKEN", "tok")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")
		t.Setenv("AUTHENTIK_DEFAULT_GROUP", "custom-group")

		prov := NewProvisionerFromEnv().(*AuthentikProvisioner)
		if prov.DefaultGroup != "custom-group" {
			t.Fatalf("Provisioner DefaultGroup = %q, want custom-group", prov.DefaultGroup)
		}
		adm := NewPlatformAdminFromEnv("https://app.example.com").(*AuthentikProvisioner)
		if adm.DefaultGroup != "custom-group" {
			t.Fatalf("PlatformAdmin DefaultGroup = %q, want custom-group", adm.DefaultGroup)
		}
	})

	t.Run("explicit empty string opts out", func(t *testing.T) {
		t.Setenv("AUTHENTIK_API_TOKEN", "tok")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")
		t.Setenv("AUTHENTIK_DEFAULT_GROUP", "")

		prov := NewProvisionerFromEnv().(*AuthentikProvisioner)
		if prov.DefaultGroup != "" {
			t.Fatalf("Provisioner DefaultGroup = %q, want empty", prov.DefaultGroup)
		}
		adm := NewPlatformAdminFromEnv("https://app.example.com").(*AuthentikProvisioner)
		if adm.DefaultGroup != "" {
			t.Fatalf("PlatformAdmin DefaultGroup = %q, want empty", adm.DefaultGroup)
		}
	})
}
