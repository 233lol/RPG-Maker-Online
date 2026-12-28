package ratelimit

import (
	"fmt"
	"testing"
	"time"
)

func TestLoginLimiterLocksAfterThresholdAndClears(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewLoginLimiter()
	l.Now = func() time.Time { return now }

	if blocked, retry := l.Blocked("ip:1.2.3.4", "acct:alice"); blocked || retry != 0 {
		t.Fatalf("fresh limiter blocked=%v retry=%d", blocked, retry)
	}
	l.RecordFailure(3, 2*time.Minute, "ip:1.2.3.4", "acct:alice")
	l.RecordFailure(3, 2*time.Minute, "ip:1.2.3.4", "acct:alice")
	if blocked, _ := l.Blocked("ip:1.2.3.4"); blocked {
		t.Fatal("locked before threshold")
	}
	l.RecordFailure(3, 2*time.Minute, "ip:1.2.3.4", "acct:alice")
	blocked, retry := l.Blocked("ip:1.2.3.4")
	if !blocked || retry != 120 {
		t.Fatalf("after threshold blocked=%v retry=%d, want true/120", blocked, retry)
	}
	// Either key triggers the block; the longest retry wins.
	now = now.Add(1500 * time.Millisecond)
	blocked, retry = l.Blocked("other", "acct:alice")
	if !blocked || retry != 119 {
		t.Fatalf("mid-lock blocked=%v retry=%d, want true/119", blocked, retry)
	}

	// Successful login clears both keys.
	l.Clear("ip:1.2.3.4", "acct:alice")
	if blocked, _ := l.Blocked("ip:1.2.3.4", "acct:alice"); blocked {
		t.Fatal("cleared key stayed blocked")
	}

	// Lock expires automatically and the stale bucket is removed.
	for i := 0; i < 3; i++ {
		l.RecordFailure(3, 2*time.Minute, "acct:bob")
	}
	if blocked, _ := l.Blocked("acct:bob"); !blocked {
		t.Fatal("bob should be locked")
	}
	now = now.Add(2 * time.Minute)
	if blocked, retry := l.Blocked("acct:bob"); blocked || retry != 0 {
		t.Fatalf("expired lock blocked=%v retry=%d", blocked, retry)
	}
	l.mu.Lock()
	_, stillThere := l.attempts["acct:bob"]
	l.mu.Unlock()
	if stillThere {
		t.Fatal("expired lock entry was not deleted")
	}
}

func TestLoginLimiterDisabledAndReset(t *testing.T) {
	l := NewLoginLimiter()
	for i := 0; i < 5; i++ {
		l.RecordFailure(0, time.Minute, "ip:x")
	}
	if blocked, _ := l.Blocked("ip:x"); blocked {
		t.Fatal("disabled limiter recorded failures")
	}

	l = NewLoginLimiter()
	l.RecordFailure(1, time.Minute, "ip:x")
	if blocked, _ := l.Blocked("ip:x"); !blocked {
		t.Fatal("expected lock after one failure")
	}
	l.Reset()
	if blocked, _ := l.Blocked("ip:x"); blocked {
		t.Fatal("Reset did not clear locks")
	}
	// Zero lock duration falls back to the default lock.
	l.RecordFailure(1, 0, "ip:y")
	if blocked, retry := l.Blocked("ip:y"); !blocked || retry < 290 {
		t.Fatalf("default lock blocked=%v retry=%d", blocked, retry)
	}
	var nilLimiter *LoginLimiter
	nilLimiter.RecordFailure(1, time.Minute, "ip:x")
	nilLimiter.Clear("ip:x")
	nilLimiter.Reset()
	if blocked, _ := nilLimiter.Blocked("ip:x"); blocked {
		t.Fatal("nil limiter reported blocked")
	}
}

func TestLoginLimiterBoundsEntries(t *testing.T) {
	l := NewLoginLimiter()
	l.maxEntries = 4
	for i := 0; i < 20; i++ {
		l.RecordFailure(2, time.Minute, fmt.Sprintf("ip:%d", i))
	}
	l.mu.Lock()
	n := len(l.attempts)
	l.mu.Unlock()
	if n > 4 {
		t.Fatalf("attempt map grew to %d, want <= 4", n)
	}
}

func TestRegisterLimiterSlidingWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewRegisterLimiter(2)
	l.Now = func() time.Time { return now }
	if limited, _ := l.Reserve("1.2.3.4"); limited {
		t.Fatal("first reserve limited")
	}
	now = now.Add(10 * time.Minute)
	if limited, _ := l.Reserve("1.2.3.4"); limited {
		t.Fatal("second reserve limited")
	}
	limited, retry := l.Reserve("1.2.3.4")
	if !limited || retry < 1 || retry > 3600 {
		t.Fatalf("third reserve limited=%v retry=%d", limited, retry)
	}
	// Other keys are unaffected.
	if limited, _ := l.Reserve("5.6.7.8"); limited {
		t.Fatal("other IP was limited")
	}
	// After the first attempt falls out of the one-hour window a new attempt fits.
	now = now.Add(51 * time.Minute)
	if limited, _ := l.Reserve("1.2.3.4"); limited {
		t.Fatal("reserve after window expiry was limited")
	}

	disabled := NewRegisterLimiter(0)
	for i := 0; i < 5; i++ {
		if limited, _ := disabled.Reserve("ip"); limited {
			t.Fatal("disabled register limiter limited")
		}
	}
}

func TestRegisterLimiterEmptyIPAndEntryCap(t *testing.T) {
	l := NewRegisterLimiter(1)
	if limited, _ := l.Reserve(""); limited {
		t.Fatal("first empty-IP reserve limited")
	}
	if limited, _ := l.Reserve(""); !limited {
		t.Fatal("second empty-IP reserve should be limited")
	}
	capped := NewRegisterLimiter(1)
	capped.maxEntries = 3
	for i := 0; i < 10; i++ {
		capped.Reserve(fmt.Sprintf("ip:%d", i))
	}
	capped.mu.Lock()
	n := len(capped.attempts)
	capped.mu.Unlock()
	if n > 3 {
		t.Fatalf("attempt map grew to %d, want <= 3", n)
	}
}

func TestLimiterMapFullUsesFallbackThrottle(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewLoginLimiter()
	l.Now = func() time.Time { return now }
	l.maxEntries = 2
	l.RecordFailure(2, time.Minute, "k1")
	l.RecordFailure(2, time.Minute, "k2")
	// New keys share the overflow bucket instead of bypassing the limiter.
	l.RecordFailure(2, time.Minute, "new1")
	if blocked, _ := l.Blocked("new2"); blocked {
		t.Fatal("overflow locked before threshold")
	}
	l.RecordFailure(2, time.Minute, "new2")
	if blocked, retry := l.Blocked("new3"); !blocked || retry < 1 {
		t.Fatalf("overflow fallback not blocking new key: blocked=%v retry=%d", blocked, retry)
	}
	if blocked, _ := l.Blocked("k1"); blocked {
		t.Fatal("tracked unrelated key was blocked by overflow")
	}

	reg := NewRegisterLimiter(1)
	reg.Now = func() time.Time { return now }
	reg.maxEntries = 2
	if limited, _ := reg.Reserve("a"); limited {
		t.Fatal("a limited")
	}
	if limited, _ := reg.Reserve("b"); limited {
		t.Fatal("b limited")
	}
	if limited, _ := reg.Reserve("c"); limited {
		t.Fatal("first overflow key limited")
	}
	if limited, retry := reg.Reserve("d"); !limited || retry < 1 {
		t.Fatalf("second overflow key limited=%v retry=%d", limited, retry)
	}
}
