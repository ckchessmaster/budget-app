package server_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/server"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// newTestLogger returns a logger recording at DEBUG so level policy is observable.
func newTestLogger() (*slog.Logger, *lockedBuffer) {
	out := &lockedBuffer{}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})), out
}

// chain mirrors the middleware order NewServer installs.
func chain(handler http.Handler, logger *slog.Logger) http.Handler {
	handler = server.RequestLogging(logger)(handler)
	handler = chimiddleware.RequestID(handler)
	return handler
}

func TestRequestLoggingRecordsFailedRequests(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed_to_load_month_budget"}` + "\n"))
	}), logger)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/budget?month=2026-11", nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("client status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "failed_to_load_month_budget") {
		t.Fatalf("client body = %q, want the error payload preserved", rec.Body.String())
	}

	logged := out.String()
	for _, want := range []string{
		"level=ERROR",
		"status=500",
		"path=/api/v1/budget",
		"failed_to_load_month_budget",
		"duration_ms=",
		"bytes=",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("expected log to contain %q, got: %s", want, logged)
		}
	}
	// The whole point of the consolidation: exactly one line per request.
	if n := strings.Count(logged, "\n"); n != 1 {
		t.Errorf("expected exactly one log line, got %d: %s", n+1, logged)
	}
}

func TestRequestLoggingLevelsFollowPolicy(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		path     string
		status   int
		wantLvl  string
		notFound bool
	}{
		{name: "fast 200 GET is debug", method: http.MethodGet, path: "/api/v1/accounts", status: 200, wantLvl: "level=DEBUG"},
		{name: "mutation is info", method: http.MethodPost, path: "/api/v1/bank/sync-now", status: 202, wantLvl: "level=INFO"},
		{name: "4xx is warn", method: http.MethodGet, path: "/api/v1/budget", status: 404, wantLvl: "level=WARN"},
		{name: "5xx is error", method: http.MethodGet, path: "/api/v1/transactions", status: 502, wantLvl: "level=ERROR"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logger, out := newTestLogger()
			handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}), logger)

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))

			logged := out.String()
			if !strings.Contains(logged, tc.wantLvl) {
				t.Errorf("expected %s in log, got: %s", tc.wantLvl, logged)
			}
		})
	}
}

func TestRequestLoggingProbesOnlyAtDebug(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"degraded"}`))
	}), logger)

	for _, path := range []string{"/healthz", "/livez"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", path, rec.Code)
		}
	}

	logged := out.String()
	if !strings.Contains(logged, "level=DEBUG") {
		t.Fatalf("expected probe requests at DEBUG, got: %s", logged)
	}
	if strings.Contains(logged, "level=ERROR") || strings.Contains(logged, "level=WARN") {
		t.Errorf("probe failures must never log above DEBUG, got: %s", logged)
	}
}

func TestRequestLoggingProbesSilentAtInfoLevel(t *testing.T) {
	out := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}), logger)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/livez", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if logged := out.String(); logged != "" {
		t.Errorf("expected no probe output at default INFO level, got: %s", logged)
	}
}

func TestRequestLoggingCapturesPanicAsFiveHundred(t *testing.T) {
	logger, out := newTestLogger()

	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(errors.New("boom"))
	})
	handler = chimiddleware.Recoverer(handler)
	handler = server.RequestLogging(logger)(handler)
	handler = chimiddleware.RequestID(handler)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/provision", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("client status = %d, want 500", rec.Code)
	}
	if logged := out.String(); !strings.Contains(logged, "path=/api/v1/workspaces/provision") {
		t.Errorf("expected panicked request to be logged, got: %s", logged)
	}
}

func TestRequestLoggingTruncatesLargeBody(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("x", 4096)))
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/transactions", nil))

	if rec.Body.Len() != 4096 {
		t.Fatalf("client body length = %d, want the full 4096 bytes untruncated", rec.Body.Len())
	}

	logged := out.String()
	idx := strings.Index(logged, "response_body=")
	if idx < 0 {
		t.Fatalf("expected a response_body attribute in: %s", logged)
	}
	// The quoted body plus the trailing "msg=request failed" suffix must stay bounded.
	if len(logged)-idx > 1024 {
		t.Errorf("logged body not truncated: %d bytes after response_body=", len(logged)-idx)
	}
}

func TestStatusRecorderForwardsFlush(t *testing.T) {
	logger, _ := newTestLogger()

	flushed := false
	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Flusher); !ok {
			t.Fatalf("wrapped writer lost http.Flusher")
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		flushed = true
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bank/sync-now", nil))

	if !flushed {
		t.Error("expected Flush to reach the underlying writer")
	}
	if rec.Body.String() != "partial" {
		t.Errorf("body = %q, want %q", rec.Body.String(), "partial")
	}
}

func TestStatusRecorderDoesNotBufferSuccessBodies(t *testing.T) {
	logger, _ := newTestLogger()

	payload := strings.Repeat("y", 4096)
	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/budget", nil))

	if rec.Body.String() != payload {
		t.Errorf("successful body was altered: length %d, want %d", rec.Body.Len(), len(payload))
	}
}

func TestRequestLoggingPromotesSlowReadsToInfo(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/budget?month=2026-11", nil))

	logged := out.String()
	if !strings.Contains(logged, "level=INFO") {
		t.Errorf("expected a read slower than the 250ms threshold at INFO, got: %s", logged)
	}
}

func TestRequestLoggingKeepsFastReadsBelowThresholdAtDebug(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts", nil))

	logged := out.String()
	if !strings.Contains(logged, "level=DEBUG") {
		t.Errorf("expected a fast 200 read at DEBUG, got: %s", logged)
	}
}

func TestRequestLoggingReportsMiddlewareTimeAsMwMs(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Mirrors what EnsureActivePlatformUser / RequireWorkspace record.
		middleware.AddStage(r.Context(), "platform_user", 7*time.Millisecond)
		middleware.AddStage(r.Context(), "workspace", 11*time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil))

	logged := out.String()
	if !strings.Contains(logged, "mw_ms=18") {
		t.Errorf("expected mw_ms=18 (7+11) in log, got: %s", logged)
	}
}

func TestRequestLoggingOmitsMwMsWhenMiddlewareRecordedNothing(t *testing.T) {
	logger, out := newTestLogger()

	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/me", nil))

	if logged := out.String(); strings.Contains(logged, "mw_ms=") {
		t.Errorf("expected no mw_ms attribute when middleware recorded nothing, got: %s", logged)
	}
}
