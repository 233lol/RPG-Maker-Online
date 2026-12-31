package app

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type chunkCountingReadCloser struct {
	data   []byte
	pos    int
	chunk  int
	reads  atomic.Int32
	closed atomic.Bool
}

func (c *chunkCountingReadCloser) Read(p []byte) (int, error) {
	c.reads.Add(1)
	if c.pos >= len(c.data) {
		return 0, io.EOF
	}
	n := c.chunk
	if n > len(p) {
		n = len(p)
	}
	if remain := len(c.data) - c.pos; n > remain {
		n = remain
	}
	copy(p, c.data[c.pos:c.pos+n])
	c.pos += n
	return n, nil
}

func (c *chunkCountingReadCloser) Close() error {
	c.closed.Store(true)
	return nil
}

func TestPackReadAheadReaderPrefetchesAndPreservesData(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), (1<<20)/16)
	src := &chunkCountingReadCloser{data: data, chunk: 16 << 10}
	reader := newPackReadAheadReader(src)
	deadline := time.Now().Add(2 * time.Second)
	for src.reads.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := src.reads.Load(); got < 2 {
		t.Fatalf("read-ahead did not prefetch chunks: reads=%d", got)
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("read-ahead data mismatch: got %d bytes, want %d", len(got), len(data))
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !src.closed.Load() {
		t.Fatal("underlying reader was not closed")
	}
	if src.reads.Load() > int32(len(data)/(16<<10))+2 {
		t.Fatalf("unexpected extra source reads: %d", src.reads.Load())
	}
}

type errorReadCloser struct {
	done bool
	err  error
}

func (r *errorReadCloser) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	copy(p, "partial")
	return len("partial"), r.err
}

func (r *errorReadCloser) Close() error { return nil }

func TestPackReadAheadReaderPropagatesErrors(t *testing.T) {
	boom := errors.New("read boom")
	reader := newPackReadAheadReader(&errorReadCloser{err: boom})
	data, err := io.ReadAll(reader)
	if string(data) != "partial" || !errors.Is(err, boom) {
		t.Fatalf("ReadAll = %q, %v; want partial + boom", data, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWrapPackReadAheadSkipsSeekersAndSmallEntries(t *testing.T) {
	small := io.NopCloser(strings.NewReader("small"))
	if got := wrapPackReadAhead(small, 4); got != small {
		t.Fatal("small reader should not be wrapped")
	}
	large := io.NopCloser(strings.NewReader(strings.Repeat("x", packReadAheadMinBytes)))
	wrapped := wrapPackReadAhead(large, packReadAheadMinBytes)
	if wrapped == large {
		t.Fatal("large non-seekable reader should be wrapped")
	}
	defer wrapped.Close()
	seeker := &seekableReadCloser{Reader: bytes.NewReader(make([]byte, packReadAheadMinBytes*2))}
	if got := wrapPackReadAhead(seeker, packReadAheadMinBytes*2); got != seeker {
		t.Fatal("seeker should not be wrapped")
	}
}

type seekableReadCloser struct {
	*bytes.Reader
}

func (s *seekableReadCloser) Close() error { return nil }
