package middleware

import (
	"context"
	"sync"
	"time"
)

type requestTimingKey struct{}

// RequestTiming accumulates named per-stage durations for a single request so the
// access log can attribute latency between middleware (auth, platform-user sync,
// workspace resolution) and the handler itself. RequestLogging attaches one per
// request; middleware record into it via AddStage. The mutex keeps the accumulator
// safe if a handler ever fans work out across goroutines that still hold ctx.
type RequestTiming struct {
	mu     sync.Mutex
	stages map[string]time.Duration
}

// NewRequestTiming returns an empty accumulator.
func NewRequestTiming() *RequestTiming {
	return &RequestTiming{stages: make(map[string]time.Duration)}
}

// WithRequestTiming attaches timing to ctx so downstream middleware can record stages.
func WithRequestTiming(ctx context.Context, t *RequestTiming) context.Context {
	if t == nil {
		return ctx
	}
	return context.WithValue(ctx, requestTimingKey{}, t)
}

// AddStage accumulates d under a named stage. It is a no-op when no accumulator is
// attached (handler-level tests, worker contexts), so callers never need to check.
func AddStage(ctx context.Context, stage string, d time.Duration) {
	t, ok := ctx.Value(requestTimingKey{}).(*RequestTiming)
	if !ok || t == nil || d <= 0 {
		return
	}
	t.mu.Lock()
	t.stages[stage] += d
	t.mu.Unlock()
}

// Total returns the sum of every recorded stage, or 0 when the accumulator is nil
// or empty.
func (t *RequestTiming) Total() time.Duration {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var sum time.Duration
	for _, d := range t.stages {
		sum += d
	}
	return sum
}
