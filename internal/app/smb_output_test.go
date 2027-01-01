package app

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

type fakeSMBWrite struct {
	off  int64
	size int
}

type fakeSMBFile struct {
	data     []byte
	offset   int64
	writes   []fakeSMBWrite
	syncs    int
	truncs   int
	closed   bool
	failNext bool
}

func (f *fakeSMBFile) WriteAt(p []byte, off int64) (int, error) {
	if f.failNext {
		f.failNext = false
		return 0, errors.New("fake write error")
	}
	end := int(off) + len(p)
	if end > len(f.data) {
		f.data = append(f.data, make([]byte, end-len(f.data))...)
	}
	copy(f.data[off:], p)
	f.writes = append(f.writes, fakeSMBWrite{off: off, size: len(p)})
	return len(p), nil
}

func (f *fakeSMBFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *fakeSMBFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		f.offset = offset
	case io.SeekCurrent:
		f.offset += offset
	case io.SeekEnd:
		f.offset = int64(len(f.data)) + offset
	default:
		return 0, errors.New("bad whence")
	}
	return f.offset, nil
}

func (f *fakeSMBFile) Truncate(size int64) error {
	f.truncs++
	f.data = f.data[:size]
	return nil
}

func (f *fakeSMBFile) Sync() error {
	f.syncs++
	return nil
}

func (f *fakeSMBFile) Close() error {
	f.closed = true
	return nil
}

func newTestSMBOutputFile(backend smbFile) *smbOutputFile {
	svc := &smbService{pool: make(chan *smbConn, 1), slots: make(chan struct{}, 1)}
	return &smbOutputFile{svc: svc, f: backend}
}

func TestSMBOutputFileBuffersSequentialWrites(t *testing.T) {
	backend := &fakeSMBFile{}
	out := newTestSMBOutputFile(backend)
	chunk := bytes.Repeat([]byte("abcdefgh"), 4<<10) // 32 KiB
	for i := 0; i < 40; i++ {
		n, err := out.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("write %d: n=%d err=%v", i, n, err)
		}
	}
	if len(backend.writes) != 1 || backend.writes[0] != (fakeSMBWrite{off: 0, size: smbOutputBufferSize}) {
		t.Fatalf("writes after fill = %+v", backend.writes)
	}
	if err := out.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(backend.writes) != 2 || backend.writes[1] != (fakeSMBWrite{off: smbOutputBufferSize, size: 8 * len(chunk)}) {
		t.Fatalf("writes after sync flush = %+v", backend.writes)
	}
	if backend.syncs != 1 {
		t.Fatalf("syncs = %d", backend.syncs)
	}
	if !bytes.Equal(backend.data, bytes.Repeat(chunk, 40)) {
		t.Fatal("flushed content mismatch")
	}

	header := bytes.Repeat([]byte{0x5a}, packHeaderSize)
	if n, err := out.WriteAt(header, 0); err != nil || n != len(header) {
		t.Fatalf("write header: n=%d err=%v", n, err)
	}
	if !bytes.Equal(backend.data[:packHeaderSize], header) {
		t.Fatal("header mismatch")
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !backend.closed {
		t.Fatal("backend not closed")
	}
}

func TestSMBOutputFileLargeWritePassesThrough(t *testing.T) {
	backend := &fakeSMBFile{}
	out := newTestSMBOutputFile(backend)
	payload := bytes.Repeat([]byte{7}, smbOutputBufferSize+123)
	n, err := out.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("write: n=%d err=%v", n, err)
	}
	if len(backend.writes) != 1 || backend.writes[0] != (fakeSMBWrite{off: 0, size: len(payload)}) {
		t.Fatalf("writes = %+v", backend.writes)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if len(backend.writes) != 1 {
		t.Fatalf("close added writes: %+v", backend.writes)
	}
}

func TestSMBOutputFileFlushesBeforeSeekReadTruncate(t *testing.T) {
	backend := &fakeSMBFile{}
	out := newTestSMBOutputFile(backend)
	if _, err := out.Write([]byte("hello world")); err != nil {
		t.Fatal(err)
	}
	if pos, err := out.Seek(0, io.SeekEnd); err != nil || pos != 11 {
		t.Fatalf("seek end = %d, %v", pos, err)
	}
	if len(backend.writes) != 1 || backend.writes[0] != (fakeSMBWrite{off: 0, size: 11}) {
		t.Fatalf("seek writes = %+v", backend.writes)
	}
	buf := make([]byte, 5)
	if n, err := out.ReadAt(buf, 6); err != nil || n != 5 || string(buf) != "world" {
		t.Fatalf("readAt = %q n=%d err=%v", buf, n, err)
	}
	if _, err := out.Write([]byte("!!")); err != nil {
		t.Fatal(err)
	}
	if err := out.Truncate(11); err != nil {
		t.Fatal(err)
	}
	if backend.truncs != 1 || len(backend.data) != 11 {
		t.Fatalf("truncate count=%d len=%d", backend.truncs, len(backend.data))
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSMBOutputFileCloseDiscardDropsBuffer(t *testing.T) {
	backend := &fakeSMBFile{}
	out := newTestSMBOutputFile(backend)
	if _, err := out.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := out.CloseDiscard(); err != nil {
		t.Fatal(err)
	}
	if len(backend.writes) != 0 {
		t.Fatalf("discard wrote data: %+v", backend.writes)
	}
	if !backend.closed {
		t.Fatal("backend not closed")
	}
}
