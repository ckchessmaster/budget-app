package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
)

// maxLoggedErrorBody bounds how much of an error response is copied into the log.
const maxLoggedErrorBody = 512

// slowRequestThreshold promotes a request to INFO once it has been in flight this long.
// 250ms sits below the slowest ordinary API reads (200-670ms observed on the cluster),
// so the reads that matter show up in Loki at the default INFO level instead of hiding
// in DEBUG.
const slowRequestThreshold = 250 * time.Millisecond

// probePaths are polled continuously by the kubelet. They are logged only at DEBUG so
// a normal cluster never sees them while an operator can still opt into them.
var probePaths = map[string]bool{
	"/healthz": true,
	"/livez":   true,
}

// statusRecorder records the response status, the byte count, and — for server errors
// only — a short prefix of the response body.
type statusRecorder struct {
	http.ResponseWriter
	status    int
	bytes     int
	errorBody []byte
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	n, err := r.ResponseWriter.Write(p)
	r.bytes += n
	if r.status >= http.StatusInternalServerError && len(r.errorBody) < maxLoggedErrorBody {
		room := maxLoggedErrorBody - len(r.errorBody)
		if len(p) < room {
			room = len(p)
		}
		r.errorBody = append(r.errorBody, p[:room]...)
	}
	return n, err
}

// Flush forwards to the wrapped writer when it supports flushing, so streaming responses
// keep working through the recorder.
func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// RequestLogging is the single HTTP access log for the server: one structured line per
// request, replacing both chi's plain-text Logger and the separate 5xx error logger that
// used to double-log failures.
//
// Level policy, so the default INFO stream stays readable:
//   - kubelet probes (/healthz, /livez) are DEBUG only, however they answered;
//   - 5xx is ERROR, carrying a bounded copy of the error payload the client saw;
//   - 4xx is WARN;
//   - slow requests (>= 250ms) and all mutations are INFO;
//   - everything else (fast 2xx/3xx reads) is DEBUG.
//
// It also attaches a middleware.RequestTiming to the request context so middleware
// (platform-user sync, workspace resolution) can report how much of duration_ms was
// spent before the handler ran; the accumulator is logged as mw_ms.
func RequestLogging(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			timing := middleware.NewRequestTiming()
			recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

			next.ServeHTTP(recorder, r.WithContext(middleware.WithRequestTiming(r.Context(), timing)))

			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				"status", recorder.status,
				"bytes", recorder.bytes,
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", chimiddleware.GetReqID(r.Context()),
			}
			if mw := timing.Total(); mw > 0 {
				attrs = append(attrs, "mw_ms", mw.Milliseconds())
			}

			level := slog.LevelDebug
			msg := "request completed"
			switch {
			case probePaths[r.URL.Path]:
				// Probes answer for themselves; only DEBUG (opt-in) sees them.
			case recorder.status >= http.StatusInternalServerError:
				level = slog.LevelError
				msg = "request failed"
				if len(recorder.errorBody) > 0 {
					attrs = append(attrs, "response_body", strings.TrimSpace(string(recorder.errorBody)))
				}
			case recorder.status >= http.StatusBadRequest:
				level = slog.LevelWarn
				msg = "request rejected"
			case time.Since(start) >= slowRequestThreshold || isMutation(r.Method):
				level = slog.LevelInfo
			}

			logger.Log(r.Context(), level, msg, attrs...)
		})
	}
}

func isMutation(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}
