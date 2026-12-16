package middleware

import (
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
)

const (
	defaultMetricsMaxSamples = 2000
	defaultMetricsWindow     = 15 * time.Minute
	maxSlowestRoutes         = 10
)

type requestSample struct {
	timestamp time.Time
	method    string
	route     string
	status    int
	duration  time.Duration
}

type RouteLatencyStat struct {
	Method        string  `json:"method"`
	Route         string  `json:"route"`
	Count         int     `json:"count"`
	P95MS         float64 `json:"p95_ms"`
	MaxMS         float64 `json:"max_ms"`
	Error5xxCount int     `json:"error_5xx_count"`
}

type APIMetricsSnapshot struct {
	WindowMinutes int                `json:"window_minutes"`
	TotalRequests int                `json:"total_requests"`
	Error5xxCount int                `json:"error_5xx_count"`
	Error5xxRate  float64            `json:"error_5xx_rate"`
	P50MS         float64            `json:"p50_ms"`
	P95MS         float64            `json:"p95_ms"`
	P99MS         float64            `json:"p99_ms"`
	SlowestRoutes []RouteLatencyStat `json:"slowest_routes"`
}

// APIMetricsRecorder tracks a bounded rolling window of API request latencies
// keyed by Chi's normalized RoutePattern (never raw URLs with IDs/tokens).
type APIMetricsRecorder struct {
	mu         sync.Mutex
	samples    []requestSample
	head       int
	count      int
	maxSamples int
	window     time.Duration
	nowFn      func() time.Time
}

func NewAPIMetricsRecorder() *APIMetricsRecorder {
	return &APIMetricsRecorder{
		samples:    make([]requestSample, defaultMetricsMaxSamples),
		maxSamples: defaultMetricsMaxSamples,
		window:     defaultMetricsWindow,
		nowFn:      time.Now,
	}
}

func (m *APIMetricsRecorder) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := m.nowFn()
		ww := chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor)

		next.ServeHTTP(ww, r)

		rctx := chi.RouteContext(r.Context())
		if rctx == nil {
			return
		}
		route := rctx.RoutePattern()
		if route == "" || route == "/livez" || route == "/healthz" || route == "/api/v1/admin/health" {
			return
		}

		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		m.Record(r.Method, route, status, m.nowFn().Sub(start))
	})
}

func (m *APIMetricsRecorder) Record(method, route string, status int, duration time.Duration) {
	if route == "" {
		return
	}
	if duration < 0 {
		duration = 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	m.samples[m.head] = requestSample{
		timestamp: m.nowFn().UTC(),
		method:    method,
		route:     route,
		status:    status,
		duration:  duration,
	}
	m.head = (m.head + 1) % m.maxSamples
	if m.count < m.maxSamples {
		m.count++
	}
}

func (m *APIMetricsRecorder) Snapshot() APIMetricsSnapshot {
	snap := APIMetricsSnapshot{
		WindowMinutes: int(m.window.Minutes()),
		SlowestRoutes: []RouteLatencyStat{},
	}

	cutoff := m.nowFn().UTC().Add(-m.window)

	m.mu.Lock()
	var active []requestSample
	if m.count > 0 {
		active = make([]requestSample, 0, m.count)
		startIdx := (m.head - m.count + m.maxSamples) % m.maxSamples
		for i := 0; i < m.count; i++ {
			s := m.samples[(startIdx+i)%m.maxSamples]
			if !s.timestamp.Before(cutoff) {
				active = append(active, s)
			}
		}
	}
	m.mu.Unlock()

	if len(active) == 0 {
		return snap
	}

	type routeKey struct {
		method string
		route  string
	}
	type routeAgg struct {
		durations []float64
		maxMS     float64
		err5xx    int
	}

	allDurations := make([]float64, 0, len(active))
	byRoute := make(map[routeKey]*routeAgg)

	for _, s := range active {
		ms := float64(s.duration.Microseconds()) / 1000.0
		allDurations = append(allDurations, ms)
		if s.status >= 500 {
			snap.Error5xxCount++
		}
		k := routeKey{method: s.method, route: s.route}
		agg, ok := byRoute[k]
		if !ok {
			agg = &routeAgg{}
			byRoute[k] = agg
		}
		agg.durations = append(agg.durations, ms)
		if ms > agg.maxMS {
			agg.maxMS = ms
		}
		if s.status >= 500 {
			agg.err5xx++
		}
	}

	snap.TotalRequests = len(active)
	snap.Error5xxRate = round2(float64(snap.Error5xxCount) / float64(snap.TotalRequests))

	sort.Float64s(allDurations)
	snap.P50MS = round1(percentile(allDurations, 0.50))
	snap.P95MS = round1(percentile(allDurations, 0.95))
	snap.P99MS = round1(percentile(allDurations, 0.99))

	routes := make([]RouteLatencyStat, 0, len(byRoute))
	for k, agg := range byRoute {
		sort.Float64s(agg.durations)
		routes = append(routes, RouteLatencyStat{
			Method:        k.method,
			Route:         k.route,
			Count:         len(agg.durations),
			P95MS:         round1(percentile(agg.durations, 0.95)),
			MaxMS:         round1(agg.maxMS),
			Error5xxCount: agg.err5xx,
		})
	}

	sort.Slice(routes, func(i, j int) bool {
		if routes[i].P95MS != routes[j].P95MS {
			return routes[i].P95MS > routes[j].P95MS
		}
		if routes[i].MaxMS != routes[j].MaxMS {
			return routes[i].MaxMS > routes[j].MaxMS
		}
		if routes[i].Count != routes[j].Count {
			return routes[i].Count > routes[j].Count
		}
		return routes[i].Route < routes[j].Route
	})

	if len(routes) > maxSlowestRoutes {
		routes = routes[:maxSlowestRoutes]
	}
	snap.SlowestRoutes = routes
	return snap
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*10000) / 10000
}
