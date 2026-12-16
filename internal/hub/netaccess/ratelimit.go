package netaccess

import (
	"sync"
	"time"
)

// RateLimiter is a fixed-window rate limit keyed by whatever a caller wants
// counted separately -- an email, an address -- so neither a guessed
// password nor a botnet spread across addresses buys unlimited tries against
// the same account.
//
// It lives in the hub's own memory, which is correct for the one process a
// self-hosted deployment runs and wrong for several behind a load balancer:
// each process would count only the attempts it happened to see, and a
// client refused by one could retry against another with a fresh window.
// Several hub processes sharing one limit need a store every one of them
// reads and writes -- the database, or a service built for exactly this,
// such as Redis -- in place of this map.
type RateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	now    func() time.Time

	attempts  map[string]*rateWindow
	lastSweep time.Time
}

// rateWindow is one key's count and when its window started.
type rateWindow struct {
	count int
	start time.Time
}

// NewRateLimiter returns a limiter of limit attempts per window, ticking on
// time.Now.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{limit: limit, window: window, now: time.Now, attempts: make(map[string]*rateWindow)}
}

// Allow records one attempt against key and reports whether it is inside the
// limit. A key whose window has elapsed starts a fresh one rather than
// carrying the old count forward, which is what makes this a fixed window
// rather than a sliding one: simpler to reason about, and precise enough for
// a sign-in form.
func (l *RateLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)

	w := l.attempts[key]
	if w == nil || now.Sub(w.start) >= l.window {
		l.attempts[key] = &rateWindow{count: 1, start: now}
		return true
	}
	if w.count >= l.limit {
		return false
	}
	w.count++
	return true
}

// sweep drops windows that have already elapsed, at most once per window: an
// attacker who tries a thousand distinct emails should not grow this map
// forever between the sign-ins that matter.
func (l *RateLimiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < l.window {
		return
	}
	l.lastSweep = now
	for key, w := range l.attempts {
		if now.Sub(w.start) >= l.window {
			delete(l.attempts, key)
		}
	}
}
