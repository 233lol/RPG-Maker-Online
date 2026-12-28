// Package ratelimit provides bounded in-memory throttles for login failures
// and self-registration attempts. State is process-local; callers supply the
// keys (already including client IP/user dimensions) and decide how to map the
// retry delay to HTTP responses.
package ratelimit

import (
	"sync"
	"time"
)

const (
	// MaxLoginEntries bounds the login throttle map under random-key floods.
	MaxLoginEntries = 10000
	// MaxRegisterEntries bounds the registration throttle map.
	MaxRegisterEntries = 5000

	defaultLoginLock = 5 * time.Minute
	cleanupThreshold = 2000
)

type attempt struct {
	fails       int
	last        time.Time
	lockedUntil time.Time
}

// LoginLimiter tracks failed authentication attempts per key (for example an
// IP key and an account key) and temporarily locks keys that exceed maxFails.
type LoginLimiter struct {
	mu         sync.Mutex
	attempts   map[string]*attempt
	overflow   attempt
	maxEntries int
	// Now is clock injection for tests; nil uses time.Now.
	Now func() time.Time
}

func (l *LoginLimiter) now() time.Time {
	if l != nil && l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// NewLoginLimiter creates an empty login limiter. Failure thresholds and lock
// durations are passed to RecordFailure so callers can keep configuration
// dynamic.
func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{
		attempts:   map[string]*attempt{},
		maxEntries: MaxLoginEntries,
	}
}

func (l *LoginLimiter) blockedKeyLocked(key string, now time.Time) (bool, int) {
	at := l.attempts[key]
	if at == nil || at.lockedUntil.IsZero() {
		return false, 0
	}
	if !now.Before(at.lockedUntil) {
		delete(l.attempts, key)
		return false, 0
	}
	retry := int(at.lockedUntil.Sub(now) / time.Second)
	if at.lockedUntil.Sub(now)%time.Second != 0 {
		retry++
	}
	if retry < 1 {
		retry = 1
	}
	return true, retry
}

// Blocked reports whether any of the given keys is currently locked and the
// longest remaining retry delay in seconds.
func (l *LoginLimiter) Blocked(keys ...string) (bool, int) {
	if l == nil {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	best := 0
	for _, key := range keys {
		if key == "" {
			continue
		}
		if locked, retry := l.blockedKeyLocked(key, now); locked && retry > best {
			best = retry
		} else if _, tracked := l.attempts[key]; !tracked && !l.overflow.lockedUntil.IsZero() && now.Before(l.overflow.lockedUntil) {
			retry := int(l.overflow.lockedUntil.Sub(now)/time.Second) + 1
			if retry > best {
				best = retry
			}
		}
	}
	return best > 0, best
}

// RecordFailure counts one failure for every non-empty key, locking keys that
// reach maxFails for lockFor. It is a no-op when maxFails <= 0; lockFor <= 0
// falls back to the default lock duration.
func (l *LoginLimiter) RecordFailure(maxFails int, lockFor time.Duration, keys ...string) {
	if l == nil || maxFails <= 0 {
		return
	}
	if lockFor <= 0 {
		lockFor = defaultLoginLock
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = map[string]*attempt{}
	}
	if len(l.attempts) > cleanupThreshold {
		for k, v := range l.attempts {
			if now.After(v.lockedUntil) && now.Sub(v.last) > lockFor {
				delete(l.attempts, k)
			}
		}
	}
	maxEntries := l.maxEntries
	if maxEntries <= 0 {
		maxEntries = MaxLoginEntries
	}
	record := func(at *attempt) {
		if !at.lockedUntil.IsZero() || now.Sub(at.last) > lockFor {
			at.fails = 0
			at.lockedUntil = time.Time{}
		}
		at.fails++
		at.last = now
		if at.fails >= maxFails {
			at.lockedUntil = now.Add(lockFor)
			at.fails = 0
		}
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		at := l.attempts[key]
		if at == nil {
			if len(l.attempts) >= maxEntries {
				// Map is full: new keys share a fallback bucket so they cannot
				// bypass throttling during a random-key flood.
				record(&l.overflow)
				continue
			}
			at = &attempt{}
			l.attempts[key] = at
		}
		record(at)
	}
}

// Clear removes throttle state for each non-empty key (successful login).
func (l *LoginLimiter) Clear(keys ...string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		if key != "" {
			delete(l.attempts, key)
		}
	}
}

// Reset clears all tracked keys.
func (l *LoginLimiter) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.attempts = map[string]*attempt{}
	l.mu.Unlock()
}

// RegisterLimiter enforces a sliding-window cap on attempts per key (client IP).
type RegisterLimiter struct {
	mu         sync.Mutex
	attempts   map[string][]time.Time
	overflow   []time.Time
	maxPerHour int
	window     time.Duration
	maxEntries int
	// Now is clock injection for tests; nil uses time.Now.
	Now func() time.Time
}

// NewRegisterLimiter creates a limiter allowing maxPerHour attempts per key in
// a one-hour sliding window. maxPerHour <= 0 disables the limit.
func NewRegisterLimiter(maxPerHour int) *RegisterLimiter {
	return &RegisterLimiter{
		attempts:   map[string][]time.Time{},
		maxPerHour: maxPerHour,
		window:     time.Hour,
		maxEntries: MaxRegisterEntries,
	}
}

func (l *RegisterLimiter) now() time.Time {
	if l != nil && l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Reset clears all tracked keys.
func (l *RegisterLimiter) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.attempts = map[string][]time.Time{}
	l.mu.Unlock()
}

// Reserve records an attempt for key and reports whether the limit has been
// exceeded. The returned retry value is in seconds when limited.
func (l *RegisterLimiter) Reserve(key string) (bool, int) {
	if l == nil || l.maxPerHour <= 0 {
		return false, 0
	}
	if key == "" {
		key = "unknown"
	}
	now := l.now()
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = map[string][]time.Time{}
	}
	if len(l.attempts) > cleanupThreshold {
		for k, times := range l.attempts {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(l.attempts, k)
			}
		}
	}
	kept := l.attempts[key][:0]
	for _, at := range l.attempts[key] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.maxPerHour {
		l.attempts[key] = kept
		retry := int(kept[0].Add(l.window).Sub(now)/time.Second) + 1
		if retry < 1 {
			retry = 1
		}
		return true, retry
	}
	maxEntries := l.maxEntries
	if maxEntries <= 0 {
		maxEntries = MaxRegisterEntries
	}
	if len(l.attempts[key]) == 0 && len(l.attempts) >= maxEntries {
		// Keep the table bounded, but apply a shared fallback bucket instead
		// of letting new keys bypass registration throttling entirely.
		overflow := l.overflow[:0]
		for _, at := range l.overflow {
			if at.After(cutoff) {
				overflow = append(overflow, at)
			}
		}
		if len(overflow) >= l.maxPerHour {
			l.overflow = overflow
			retry := int(overflow[0].Add(l.window).Sub(now)/time.Second) + 1
			if retry < 1 {
				retry = 1
			}
			return true, retry
		}
		l.overflow = append(overflow, now)
		return false, 0
	}
	l.attempts[key] = append(kept, now)
	return false, 0
}
