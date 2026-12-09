package auth

import (
	"sync"
	"time"
)

// RateLimiter limits failed login attempts per key (client IP) with a
// sliding window: after Max failures within Window, further attempts are
// refused until the oldest failure leaves the window.
type RateLimiter struct {
	Max    int
	Window time.Duration

	mu       sync.Mutex
	failures map[string][]time.Time
	now      func() time.Time
}

// NewRateLimiter returns a limiter allowing max failures per window.
func NewRateLimiter(max int, window time.Duration) *RateLimiter {
	return &RateLimiter{Max: max, Window: window, failures: map[string][]time.Time{}, now: time.Now}
}

func (r *RateLimiter) prune(key string, now time.Time) []time.Time {
	list := r.failures[key]
	i := 0
	for i < len(list) && now.Sub(list[i]) >= r.Window {
		i++
	}
	list = list[i:]
	if len(list) == 0 {
		delete(r.failures, key)
	} else {
		r.failures[key] = list
	}
	return list
}

// Allowed reports whether key may attempt a login now. If not, it also
// returns how long to wait.
func (r *RateLimiter) Allowed(key string) (bool, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	list := r.prune(key, now)
	if len(list) < r.Max {
		return true, 0
	}
	return false, r.Window - now.Sub(list[0])
}

// Fail records a failed attempt.
func (r *RateLimiter) Fail(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.failures[key] = append(r.prune(key, now), now)
	// Bound memory: occasionally drop stale keys.
	if len(r.failures) > 10000 {
		for k := range r.failures {
			r.prune(k, now)
		}
	}
}

// Reset clears failures for key (after a successful login).
func (r *RateLimiter) Reset(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.failures, key)
}
