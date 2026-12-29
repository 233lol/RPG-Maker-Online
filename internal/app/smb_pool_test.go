package app

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func newTestSMBSvc(t *testing.T, max int) *smbService {
	t.Helper()
	svc, err := newSMBService(smbBackendConfig{Host: "127.0.0.1", Share: "games", Username: "u"}, 1)
	if err != nil {
		t.Fatalf("newSMBService: %v", err)
	}
	svc.pool = make(chan *smbConn, max)
	svc.slots = make(chan struct{}, max)
	return svc
}

func TestNewSMBServiceHonorsConfiguredPoolSize(t *testing.T) {
	svc, err := newSMBService(smbBackendConfig{Host: "127.0.0.1", Share: "games", Username: "u"}, 1, 3)
	if err != nil {
		t.Fatalf("newSMBService: %v", err)
	}
	defer svc.close()
	if cap(svc.pool) != 3 || cap(svc.slots) != 3 {
		t.Fatalf("pool sizes = %d/%d, want 3/3", cap(svc.pool), cap(svc.slots))
	}
	if got := (&Config{SMBPoolSize: 1000}).EffectiveSMBPoolSize(); got != maxSMBPoolSize {
		t.Fatalf("clamped pool size = %d, want %d", got, maxSMBPoolSize)
	}
	if got := (&Config{}).EffectiveSMBPoolSize(); got != defaultSMBPoolSize {
		t.Fatalf("default pool size = %d, want %d", got, defaultSMBPoolSize)
	}
	if got := (&Config{}).SMBStreamIdleTimeout(); got != 0 {
		t.Fatalf("zero config stream idle timeout = %v, want 0", got)
	}
	if got := (&Config{SMBStreamIdleTimeoutMinutes: 3}).SMBStreamIdleTimeout(); got != 3*time.Minute {
		t.Fatalf("stream idle timeout = %v, want 3m", got)
	}
}

type slowByteReader struct {
	delay time.Duration
}

func (r *slowByteReader) Read(p []byte) (int, error) {
	time.Sleep(r.delay)
	p[0] = 'a'
	return 1, nil
}

func TestSMBStreamReaderIdleTimeoutResetsWhileProgressing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timedOut := &atomic.Bool{}
	const idle = 70 * time.Millisecond
	reader := &smbOpenedReader{
		Reader:      &slowByteReader{delay: 10 * time.Millisecond},
		cancel:      cancel,
		idleTimeout: idle,
		timedOut:    timedOut,
		release:     func(bool) {},
	}
	reader.idle = newSMBStreamIdleTimer(idle, cancel, timedOut)
	defer reader.idle.Stop()
	buf := make([]byte, 1)
	for i := 0; i < 3; i++ {
		if n, err := reader.Read(buf); err != nil || n != 1 {
			t.Fatalf("Read #%d = %d, %v", i, n, err)
		}
	}
	// The per-read timeout was reset by progress, so it must not have fired yet.
	if timedOut.Load() || ctx.Err() != nil {
		t.Fatal("idle timeout fired while data was still flowing")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("idle timeout did not cancel stalled stream")
	}
	if !timedOut.Load() {
		t.Fatal("idle timeout did not mark the reader as timed out")
	}
}

func TestSMBServiceBoundsConcurrentConnections(t *testing.T) {
	svc := newTestSMBSvc(t, 2)
	started := make(chan struct{}, 4)
	allow := make(chan struct{})
	var dials atomic.Int32
	svc.dialFn = func(ctx context.Context) (*smbConn, error) {
		dials.Add(1)
		started <- struct{}{}
		select {
		case <-allow:
			return &smbConn{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	type result struct {
		c   *smbConn
		err error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			c, err := svc.acquire(context.Background())
			results <- result{c, err}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("dial did not start")
		}
	}

	// All slots are busy, so a third acquisition must wait rather than dial a
	// third SMB session.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := svc.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquire while pool is full: err = %v, want deadline exceeded", err)
	}
	if got := dials.Load(); got != 2 {
		t.Fatalf("dial count = %d, want 2", got)
	}

	close(allow)
	first := <-results
	second := <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("acquire failed: %v / %v", first.err, second.err)
	}

	// Released connections are reused without dialing again.
	svc.release(first.c, true)
	svc.release(second.c, true)
	reused, err := svc.acquire(context.Background())
	if err != nil {
		t.Fatalf("reuse acquire: %v", err)
	}
	if got := dials.Load(); got != 2 {
		t.Fatalf("dial count after reuse = %d, want 2", got)
	}
	svc.release(reused, true)
	svc.close()
}

func fakeSMBConn(t *testing.T) (*smbConn, net.Conn) {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return &smbConn{conn: server}, client
}

func assertConnClosed(t *testing.T, client net.Conn) {
	t.Helper()
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	var buf [1]byte
	if _, err := client.Read(buf[:]); err == nil {
		t.Fatal("connection was not closed")
	}
}

func TestSMBServiceCloseDrainsPoolAndRejectsNewWork(t *testing.T) {
	svc := newTestSMBSvc(t, 2)
	conn1, client1 := fakeSMBConn(t)
	conn2, client2 := fakeSMBConn(t)
	queue := []*smbConn{conn1, conn2}
	var dials atomic.Int32
	svc.dialFn = func(ctx context.Context) (*smbConn, error) {
		dials.Add(1)
		c := queue[0]
		queue = queue[1:]
		return c, nil
	}

	c1, err := svc.acquire(context.Background())
	if err != nil {
		t.Fatalf("acquire 1: %v", err)
	}
	c2, err := svc.acquire(context.Background())
	if err != nil {
		t.Fatalf("acquire 2: %v", err)
	}
	// Return the first connection to the idle pool, keep the second in flight.
	svc.release(c1, true)
	if len(svc.pool) != 1 {
		t.Fatalf("idle pool length = %d, want 1", len(svc.pool))
	}

	svc.close()
	if len(svc.pool) != 0 {
		t.Fatalf("idle pool length after close = %d, want 0", len(svc.pool))
	}
	assertConnClosed(t, client1)

	// A connection checked out during close is closed on release, not returned.
	svc.release(c2, true)
	if len(svc.pool) != 0 {
		t.Fatalf("released connection entered closed pool")
	}
	assertConnClosed(t, client2)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := svc.acquire(ctx); !errors.Is(err, errSMBServiceClosed) {
		t.Fatalf("acquire after close: err = %v, want errSMBServiceClosed", err)
	}
	if !errors.Is(errSMBServiceClosed, errStorageUnavailable) {
		t.Fatal("closed error must be classified as storage unavailable")
	}
	if got := dials.Load(); got != 2 {
		t.Fatalf("dial count after close = %d, want 2", got)
	}
}
