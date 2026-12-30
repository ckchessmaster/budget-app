package idp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAuthentikProvisioner_LookupOrPrepareUser(t *testing.T) {
	t.Run("existing user without default group is added via add_user", func(t *testing.T) {
		userUUID := uuid.New()
		groupUUID := uuid.New().String()
		var addUserPK int
		var addUserCalled bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer ak_secret" {
				t.Fatalf("missing bearer token: %q", r.Header.Get("Authorization"))
			}
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				if got := r.URL.Query().Get("email"); got != "Jane@Example.com" {
					t.Fatalf("query email = %q", got)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{
						{"pk": 42, "uuid": userUUID.String(), "email": "jane@example.com", "name": "Jane Kingdon", "groups": []string{}},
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
				t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		p.DefaultGroup = "budget-users"

		got, err := p.LookupOrPrepareUser(context.Background(), "Jane@Example.com")
		if err != nil {
			t.Fatalf("LookupOrPrepareUser failed: %v", err)
		}
		if got.UserUUID != userUUID || got.IsNewUser || got.EnrollmentRequired {
			t.Fatalf("unexpected result: %+v", got)
		}
		if got.DisplayName != "Jane Kingdon" {
			t.Fatalf("DisplayName = %q, want Jane Kingdon", got.DisplayName)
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
				t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		p.DefaultGroup = "budget-users"

		got, err := p.LookupOrPrepareUser(context.Background(), "member@example.com")
		if err != nil {
			t.Fatalf("LookupOrPrepareUser failed: %v", err)
		}
		if got.UserUUID != userUUID || got.IsNewUser || got.EnrollmentRequired {
			t.Fatalf("unexpected result: %+v", got)
		}
	})

	t.Run("net-new email returns EnrollmentRequired without creating user", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/" {
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
				return
			}
			t.Fatalf("must not call %s %s for net-new user", r.Method, r.URL.Path)
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
		got, err := p.LookupOrPrepareUser(context.Background(), "new@example.com")
		if err != nil {
			t.Fatalf("LookupOrPrepareUser failed: %v", err)
		}
		if !got.IsNewUser || !got.EnrollmentRequired || got.UserUUID != uuid.Nil {
			t.Fatalf("unexpected result: %+v", got)
		}
	})

	t.Run("errors propagate with HTTP status", func(t *testing.T) {
		for _, code := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				_, _ = w.Write([]byte("error"))
			}))
			p := NewAuthentikProvisioner(srv.URL, "ak_secret", srv.Client())
			_, err := p.LookupOrPrepareUser(context.Background(), "jane@example.com")
			srv.Close()
			if err == nil || !strings.Contains(err.Error(), "HTTP") {
				t.Fatalf("code %d: expected HTTP error, got %v", code, err)
			}
		}
	})
}

func TestAuthentikProvisioner_EmailExists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("email") == "taken@example.com" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{{"email": "TAKEN@example.com"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{{"email": "other@example.com"}},
		})
	}))
	defer srv.Close()

	p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
	exists, err := p.EmailExists(context.Background(), "taken@example.com")
	if err != nil || !exists {
		t.Fatalf("EmailExists(taken) = (%v, %v), want (true, nil)", exists, err)
	}
	exists, err = p.EmailExists(context.Background(), "free@example.com")
	if err != nil || exists {
		t.Fatalf("EmailExists(free) = (%v, %v), want (false, nil)", exists, err)
	}
}

func TestAuthentikProvisioner_EnrollmentInvitations(t *testing.T) {
	expires := time.Now().UTC().Add(7 * 24 * time.Hour).Truncate(time.Second)

	t.Run("creates single-use invitation, caches flow pk, and formats URL", func(t *testing.T) {
		var flowLookups atomic.Int32
		var createdPayload map[string]any
		flowPK := uuid.New().String()
		invPK := uuid.New().String()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/flows/instances/budget-enrollment/":
				flowLookups.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": flowPK, "slug": "budget-enrollment"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/stages/invitation/invitations/":
				_ = json.NewDecoder(r.Body).Decode(&createdPayload)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": invPK})
			default:
				t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		nextURL := "https://budget.example.com/login?next=%2Fbudget"
		res, err := p.EnsureEnrollmentInvitation(context.Background(), "", "Mike@Example.com", expires, nextURL)
		if err != nil {
			t.Fatalf("EnsureEnrollmentInvitation failed: %v", err)
		}
		if res.Reused || res.InvitationPK != invPK {
			t.Fatalf("unexpected result: %+v", res)
		}
		if createdPayload["single_use"] != true || createdPayload["flow"] != flowPK {
			t.Fatalf("unexpected payload: %+v", createdPayload)
		}
		if createdPayload["expires"] != expires.Format(time.RFC3339) {
			t.Fatalf("expires = %v, want %s", createdPayload["expires"], expires.Format(time.RFC3339))
		}
		fixed, _ := createdPayload["fixed_data"].(map[string]any)
		if fixed["email"] != "mike@example.com" {
			t.Fatalf("fixed_data = %#v, want email=mike@example.com", fixed)
		}

		parsed, err := url.Parse(res.EnrollmentURL)
		if err != nil {
			t.Fatalf("parse enrollment URL: %v", err)
		}
		if parsed.Path != "/if/flow/budget-enrollment/" || parsed.Query().Get("itoken") != invPK || parsed.Query().Get("next") != nextURL {
			t.Fatalf("unexpected enrollment URL %q", res.EnrollmentURL)
		}

		// Second create reuses cached flow PK.
		_, err = p.EnsureEnrollmentInvitation(context.Background(), "", "second@example.com", expires, nextURL)
		if err != nil {
			t.Fatalf("second EnsureEnrollmentInvitation failed: %v", err)
		}
		if flowLookups.Load() != 1 {
			t.Fatalf("expected 1 cached flow lookup, got %d", flowLookups.Load())
		}
	})

	t.Run("reuses existing valid invitation without POST", func(t *testing.T) {
		existingPK := uuid.New().String()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v3/stages/invitation/invitations/"+existingPK+"/" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pk":         existingPK,
					"expires":    expires.Format(time.RFC3339),
					"fixed_data": map[string]any{"email": "mike@example.com"},
				})
				return
			}
			t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		res, err := p.EnsureEnrollmentInvitation(context.Background(), existingPK, "Mike@Example.com", expires, "https://budget.example.com/login?next=%2Fbudget")
		if err != nil {
			t.Fatalf("EnsureEnrollmentInvitation failed: %v", err)
		}
		if !res.Reused || res.InvitationPK != existingPK {
			t.Fatalf("expected reused invitation %s, got %+v", existingPK, res)
		}
	})

	t.Run("gracefully handles 404 on stored invitation pk by checking EmailExists before minting replacement", func(t *testing.T) {
		deletedPK := uuid.New().String()
		newPK := uuid.New().String()
		flowPK := uuid.New().String()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/stages/invitation/invitations/"+deletedPK+"/":
				w.WriteHeader(http.StatusNotFound)
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/flows/instances/budget-enrollment/":
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": flowPK, "slug": "budget-enrollment"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/stages/invitation/invitations/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": newPK})
			default:
				t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		res, err := p.EnsureEnrollmentInvitation(context.Background(), deletedPK, "mike@example.com", expires, "https://budget.example.com/login")
		if err != nil {
			t.Fatalf("EnsureEnrollmentInvitation failed: %v", err)
		}
		if res.Reused || res.InvitationPK != newPK {
			t.Fatalf("expected new invitation %s, got %+v", newPK, res)
		}
	})

	t.Run("refuses to remint on 404 when single-use invitation was already consumed and user exists", func(t *testing.T) {
		consumedPK := uuid.New().String()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/stages/invitation/invitations/"+consumedPK+"/":
				w.WriteHeader(http.StatusNotFound)
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/core/users/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{{"email": "mike@example.com"}},
				})
			default:
				t.Fatalf("must not call %s %s when user already exists", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		if _, err := p.EnsureEnrollmentInvitation(context.Background(), consumedPK, "mike@example.com", expires, "https://budget.example.com/login"); !errors.Is(err, ErrEmailAlreadyExists) {
			t.Fatalf("expected ErrEmailAlreadyExists, got %v", err)
		}
	})

	t.Run("rejects email mismatch on live invitation without deleting or reminting", func(t *testing.T) {
		otherPK := uuid.New().String()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/v3/stages/invitation/invitations/"+otherPK+"/" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pk":         otherPK,
					"expires":    expires.Format(time.RFC3339),
					"fixed_data": map[string]any{"email": "other@example.com"},
				})
				return
			}
			t.Fatalf("must not call %s %s on email mismatch", r.Method, r.URL.Path)
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		if _, err := p.EnsureEnrollmentInvitation(context.Background(), otherPK, "mike@example.com", expires, "https://budget.example.com/login"); !errors.Is(err, ErrInvitationEmailMismatch) {
			t.Fatalf("expected ErrInvitationEmailMismatch, got %v", err)
		}
	})

	t.Run("replaces expired invitation for same email after best-effort delete", func(t *testing.T) {
		oldPK := uuid.New().String()
		newPK := uuid.New().String()
		flowPK := uuid.New().String()
		var deletedOld bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/stages/invitation/invitations/"+oldPK+"/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pk":         oldPK,
					"expires":    time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
					"fixed_data": map[string]any{"email": "mike@example.com"},
				})
			case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/stages/invitation/invitations/"+oldPK+"/":
				deletedOld = true
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/flows/instances/budget-enrollment/":
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": flowPK, "slug": "budget-enrollment"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/stages/invitation/invitations/":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": newPK})
			default:
				t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		res, err := p.EnsureEnrollmentInvitation(context.Background(), oldPK, "mike@example.com", expires, "https://budget.example.com/login")
		if err != nil {
			t.Fatalf("EnsureEnrollmentInvitation failed: %v", err)
		}
		if !deletedOld || res.Reused || res.InvitationPK != newPK {
			t.Fatalf("deletedOld=%v res=%+v", deletedOld, res)
		}
	})

	t.Run("refreshes cached flow pk once when POST rejects stale flow", func(t *testing.T) {
		var flowCalls atomic.Int32
		var postCalls atomic.Int32
		stalePK := uuid.New().String()
		freshPK := uuid.New().String()
		invPK := uuid.New().String()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v3/flows/instances/budget-enrollment/":
				n := flowCalls.Add(1)
				pk := stalePK
				if n > 1 {
					pk = freshPK
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": pk, "slug": "budget-enrollment"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v3/stages/invitation/invitations/":
				n := postCalls.Add(1)
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if n == 1 && body["flow"] == stalePK {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"flow":["Invalid pk"]}`))
					return
				}
				if body["flow"] != freshPK {
					t.Fatalf("expected retry with fresh flow pk %s, got %v", freshPK, body["flow"])
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"pk": invPK})
			default:
				t.Fatalf("unexpected call %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		res, err := p.EnsureEnrollmentInvitation(context.Background(), "", "retry@example.com", expires, "https://budget.example.com/login")
		if err != nil {
			t.Fatalf("EnsureEnrollmentInvitation failed: %v", err)
		}
		if res.InvitationPK != invPK || flowCalls.Load() != 2 || postCalls.Load() != 2 {
			t.Fatalf("res=%+v flowCalls=%d postCalls=%d", res, flowCalls.Load(), postCalls.Load())
		}
	})

	t.Run("DeleteInvitation is idempotent on empty and 404, fails closed on 500", func(t *testing.T) {
		mode := http.StatusNoContent
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(mode)
		}))
		defer srv.Close()

		p := NewAuthentikProvisioner(srv.URL, "ak_tok", srv.Client())
		if err := p.DeleteInvitation(context.Background(), ""); err != nil {
			t.Fatalf("empty pk: %v", err)
		}
		if err := p.DeleteInvitation(context.Background(), "inv-1"); err != nil {
			t.Fatalf("204: %v", err)
		}
		mode = http.StatusNotFound
		if err := p.DeleteInvitation(context.Background(), "inv-1"); err != nil {
			t.Fatalf("404: %v", err)
		}
		mode = http.StatusInternalServerError
		if err := p.DeleteInvitation(context.Background(), "inv-1"); err == nil {
			t.Fatal("expected error on 500")
		}
	})
}

func TestAuthentikProvisioner_UserLifecycle(t *testing.T) {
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
}

func TestNoopIdentityProvisioner(t *testing.T) {
	p := &NoopIdentityProvisioner{AppPublicURL: "https://budget.example.com"}
	u1, err := p.LookupOrPrepareUser(context.Background(), "member@dev.local")
	if err != nil {
		t.Fatalf("LookupOrPrepareUser failed: %v", err)
	}
	if u1.UserUUID.String() != "00000000-0000-0000-0000-000000000002" || u1.IsNewUser || u1.EnrollmentRequired {
		t.Fatalf("unexpected dev member: %+v", u1)
	}

	u2, _ := p.LookupOrPrepareUser(context.Background(), "custom@example.com")
	u2b, _ := p.LookupOrPrepareUser(context.Background(), "CUSTOM@example.com")
	if u2.UserUUID == uuid.Nil || u2.UserUUID != u2b.UserUUID {
		t.Fatalf("expected deterministic UUID, got %s vs %s", u2.UserUUID, u2b.UserUUID)
	}

	if exists, err := p.EmailExists(context.Background(), "x@example.com"); err != nil || exists {
		t.Fatalf("EmailExists = (%v, %v), want (false, nil)", exists, err)
	}

	inv, err := p.EnsureEnrollmentInvitation(context.Background(), "", "new@example.com", time.Now().Add(time.Hour), "https://budget.example.com/login?next=%2Fbudget")
	if err != nil || inv.InvitationPK == "" || inv.EnrollmentURL != "https://budget.example.com/login?next=%2Fbudget" || inv.Reused {
		t.Fatalf("EnsureEnrollmentInvitation(new) = (%+v, %v)", inv, err)
	}
	inv2, err := p.EnsureEnrollmentInvitation(context.Background(), inv.InvitationPK, "new@example.com", time.Now().Add(time.Hour), "https://budget.example.com/invite?token=abc&complete=1")
	if err != nil || !inv2.Reused || inv2.InvitationPK != inv.InvitationPK || !strings.Contains(inv2.EnrollmentURL, "/login?next=%2Finvite") {
		t.Fatalf("EnsureEnrollmentInvitation(reused) = (%+v, %v)", inv2, err)
	}
	if err := p.DeleteInvitation(context.Background(), inv.InvitationPK); err != nil {
		t.Fatalf("DeleteInvitation: %v", err)
	}
}

func TestBuildSafeReturnURL(t *testing.T) {
	if got := BuildSafeReturnURL("https://budget.example.com/", "/invite?token=abc&complete=1"); got != "https://budget.example.com/invite?token=abc&complete=1" {
		t.Fatalf("valid relative path = %q", got)
	}
	for _, bad := range []string{"", "https://evil.com/x", "//evil.com", "/\\evil.com", "/ok\r\nInject: 1"} {
		if got := BuildSafeReturnURL("https://budget.example.com", bad); got != "https://budget.example.com/budget" {
			t.Fatalf("bad %q = %q, want fallback", bad, got)
		}
	}
}

func TestProvisionerEnvParsing(t *testing.T) {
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

	t.Run("defaults group and enrollment flow slug", func(t *testing.T) {
		restoreEnv("AUTHENTIK_DEFAULT_GROUP")
		restoreEnv("AUTHENTIK_ENROLLMENT_FLOW_SLUG")
		_ = os.Unsetenv("AUTHENTIK_DEFAULT_GROUP")
		_ = os.Unsetenv("AUTHENTIK_ENROLLMENT_FLOW_SLUG")
		t.Setenv("AUTHENTIK_API_TOKEN", "tok")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")

		prov := NewProvisionerFromEnv().(*AuthentikProvisioner)
		if prov.DefaultGroup != DefaultAuthentikGroup || prov.EnrollmentFlowSlug != DefaultEnrollmentFlowSlug {
			t.Fatalf("unexpected provisioner defaults: %+v", prov)
		}
		adm := NewPlatformAdminFromEnv("https://app.example.com").(*AuthentikProvisioner)
		if adm.DefaultGroup != DefaultAuthentikGroup || adm.EnrollmentFlowSlug != DefaultEnrollmentFlowSlug {
			t.Fatalf("unexpected admin defaults: %+v", adm)
		}
	})

	t.Run("custom group and flow slug are preserved", func(t *testing.T) {
		t.Setenv("AUTHENTIK_API_TOKEN", "tok")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")
		t.Setenv("AUTHENTIK_DEFAULT_GROUP", "custom-group")
		t.Setenv("AUTHENTIK_ENROLLMENT_FLOW_SLUG", "custom-enrollment")

		prov := NewProvisionerFromEnv().(*AuthentikProvisioner)
		if prov.DefaultGroup != "custom-group" || prov.EnrollmentFlowSlug != "custom-enrollment" {
			t.Fatalf("unexpected custom config: %+v", prov)
		}
		adm := NewPlatformAdminFromEnv("https://app.example.com").(*AuthentikProvisioner)
		if adm.DefaultGroup != "custom-group" || adm.EnrollmentFlowSlug != "custom-enrollment" {
			t.Fatalf("unexpected custom admin config: %+v", adm)
		}
	})

	t.Run("empty default group opts out and blank slug falls back", func(t *testing.T) {
		t.Setenv("AUTHENTIK_API_TOKEN", "tok")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")
		t.Setenv("AUTHENTIK_DEFAULT_GROUP", "")
		t.Setenv("AUTHENTIK_ENROLLMENT_FLOW_SLUG", "   ")

		prov := NewProvisionerFromEnv().(*AuthentikProvisioner)
		if prov.DefaultGroup != "" || prov.EnrollmentFlowSlug != DefaultEnrollmentFlowSlug {
			t.Fatalf("unexpected empty config: %+v", prov)
		}
	})

	t.Run("missing token or base URL returns noop", func(t *testing.T) {
		t.Setenv("AUTHENTIK_API_TOKEN", "")
		t.Setenv("AUTHENTIK_BASE_URL", "https://auth.example.com")
		if _, ok := NewProvisionerFromEnv().(*NoopIdentityProvisioner); !ok {
			t.Fatal("expected NoopIdentityProvisioner")
		}
		if _, ok := NewPlatformAdminFromEnv("https://app.example.com").(*NoopIdentityProvisioner); !ok {
			t.Fatal("expected NoopIdentityProvisioner for platform admin")
		}
	})
}

// Keep errors import used if needed in future subtests.
var _ = errors.Is
