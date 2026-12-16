package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestAPIMetricsRecorder_MiddlewareAndSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	rec := NewAPIMetricsRecorder()
	rec.nowFn = func() time.Time { return now }

	r := chi.NewRouter()
	r.Use(rec.Middleware)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/api/v1/admin/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/api/v1/workspaces/{id}/accounts", func(w http.ResponseWriter, r *http.Request) {
		now = now.Add(25 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	})
	r.Post("/api/v1/transactions", func(w http.ResponseWriter, r *http.Request) {
		now = now.Add(120 * time.Millisecond)
		w.WriteHeader(http.StatusInternalServerError)
	})

	// Excluded endpoints should not be recorded
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/admin/health", nil))

	// Recorded endpoints
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/123e4567-e89b-12d3-a456-426614174000/accounts", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/transactions", nil))

	snap := rec.Snapshot()
	if snap.TotalRequests != 2 {
		t.Fatalf("TotalRequests = %d, want 2", snap.TotalRequests)
	}
	if snap.Error5xxCount != 1 {
		t.Fatalf("Error5xxCount = %d, want 1", snap.Error5xxCount)
	}
	if len(snap.SlowestRoutes) != 2 {
		t.Fatalf("len(SlowestRoutes) = %d, want 2", len(snap.SlowestRoutes))
	}
	// Verify normalized RoutePattern (no raw UUIDs)
	if snap.SlowestRoutes[0].Route != "/api/v1/transactions" {
		t.Fatalf("slowest route = %q, want /api/v1/transactions", snap.SlowestRoutes[0].Route)
	}
	if snap.SlowestRoutes[1].Route != "/api/v1/workspaces/{id}/accounts" {
		t.Fatalf("second route = %q, want /api/v1/workspaces/{id}/accounts", snap.SlowestRoutes[1].Route)
	}

	// Advance past 15m window -> samples expire
	now = now.Add(16 * time.Minute)
	expired := rec.Snapshot()
	if expired.TotalRequests != 0 {
		t.Fatalf("expected 0 requests after window expiry, got %d", expired.TotalRequests)
	}
}
