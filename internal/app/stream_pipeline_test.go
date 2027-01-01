package app

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"testing"
)

func TestPackChunkQueuePreservesOrderAcrossPooledChunks(t *testing.T) {
	q := newPackChunkQueue(2 * nodePackChunkSize)
	payload := bytes.Repeat([]byte("0123456789abcdef"), (5*nodePackChunkSize+123)/16+1)
	payload = payload[:5*nodePackChunkSize+123]
	writeErr := make(chan error, 1)
	go func() {
		n, err := q.Write(payload)
		if err == nil && n != len(payload) {
			err = io.ErrShortWrite
		}
		q.CloseWithError(err)
		writeErr <- err
	}()
	got, err := io.ReadAll(q)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("write: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("queue content mismatch: got %d bytes, want %d", len(got), len(payload))
	}
	if n, err := q.Read(make([]byte, 16)); n != 0 || err != io.EOF {
		t.Fatalf("read after close = %d, %v", n, err)
	}
}

func TestDetectGameFromPackScanMatchesLocalDetection(t *testing.T) {
	fx := newBenchFixture(t)
	ctx := context.Background()
	want, ok := detectGameFS(ctx, newLocalGameFS(fx.dir, ""), "BenchGame")
	if !ok {
		t.Fatal("local detectGameFS failed")
	}
	scan, err := scanPackDirectory(ctx, fx.dir, filepath.Join(t.TempDir(), "out.rmopk"), false, 0)
	if err != nil {
		t.Fatalf("scanPackDirectory: %v", err)
	}
	got, ok := detectGameFromPackScan(ctx, fx.dir, scan)
	if !ok {
		t.Fatal("detectGameFromPackScan failed")
	}
	if got.Engine != want.Engine || got.WebPrefix != want.WebPrefix || got.Name != want.Name || got.Version != want.Version {
		t.Fatalf("scan detection = %+v, want %+v", got, want)
	}
}
