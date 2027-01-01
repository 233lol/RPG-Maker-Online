package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type recordingWriter struct {
	writes [][]byte
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.writes = append(w.writes, append([]byte(nil), p...))
	return len(p), nil
}

func TestPackSinkBufferBatchesSmallWrites(t *testing.T) {
	rec := &recordingWriter{}
	var b packSinkBuffer
	b.dst = rec
	chunk := bytes.Repeat([]byte("abcdefgh"), 4<<10) // 32 KiB
	for i := 0; i < 40; i++ {
		n, err := b.write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("write %d: n=%d err=%v", i, n, err)
		}
	}
	if len(rec.writes) != 1 || len(rec.writes[0]) != remotePackSinkBufferSize {
		t.Fatalf("writes after fill = %d sizes", len(rec.writes))
	}
	if err := b.flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if len(rec.writes) != 2 || len(rec.writes[1]) != 8*len(chunk) {
		t.Fatalf("writes after flush = %d", len(rec.writes))
	}
	if !bytes.Equal(bytes.Join(rec.writes, nil), bytes.Repeat(chunk, 40)) {
		t.Fatal("buffered content mismatch")
	}

	bigRec := &recordingWriter{}
	big := &packSinkBuffer{dst: bigRec}
	payload := make([]byte, remotePackSinkBufferSize+123)
	if n, err := big.write(payload); err != nil || n != len(payload) {
		t.Fatalf("large write: n=%d err=%v", n, err)
	}
	if len(bigRec.writes) != 1 || len(bigRec.writes[0]) != len(payload) {
		t.Fatalf("large write was not passed through directly: %d writes", len(bigRec.writes))
	}
}

type headerCountingPackSource struct {
	packSource
	headerReads int
}

func (s *headerCountingPackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	if off == 0 {
		s.headerReads++
	}
	return s.packSource.OpenRange(ctx, off, length)
}

func TestValidateReceivedPackLoadsIndexOnce(t *testing.T) {
	fx := newBenchFixture(t)
	packPath := filepath.Join(t.TempDir(), "game.rmopk")
	res, err := PackToFile(context.Background(), fx.dir, packPath, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	src := &headerCountingPackSource{packSource: newLocalPackSource(packPath)}
	app := &App{}
	meta, err := app.validateReceivedPack(context.Background(), src, "BenchGame", res.Files, res.TotalBytes)
	if err != nil {
		t.Fatalf("validateReceivedPack: %v", err)
	}
	if meta.Engine == "" {
		t.Fatal("missing detected engine")
	}
	if src.headerReads != 1 {
		t.Fatalf("header/index read %d times, want 1", src.headerReads)
	}
}

func TestLocalPackSinkPatchesBufferedHeader(t *testing.T) {
	for _, noSync := range []bool{false, true} {
		t.Run(map[bool]string{false: "Sync", true: "NoSync"}[noSync], func(t *testing.T) {
			dir := t.TempDir()
			finalPath := filepath.Join(dir, "game.rmopk")
			sink, err := newLocalPackSink(finalPath, noSync)
			if err != nil {
				t.Fatal(err)
			}
			defer sink.Abort()
			chunk := bytes.Repeat([]byte{0}, 32<<10)
			for i := 0; i < 40; i++ {
				if _, err := sink.Write(chunk); err != nil {
					t.Fatalf("write: %v", err)
				}
			}
			header := bytes.Repeat([]byte{0x5a}, packHeaderSize)
			if err := sink.PatchHeader(header); err != nil {
				t.Fatalf("patch header: %v", err)
			}
			data, err := os.ReadFile(sink.tmpPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) != 40*len(chunk) {
				t.Fatalf("size = %d, want %d", len(data), 40*len(chunk))
			}
			if !bytes.Equal(data[:packHeaderSize], header) {
				t.Fatal("patched header mismatch")
			}
			if err := sink.Commit(t.Context()); err != nil {
				t.Fatalf("commit: %v", err)
			}
			if _, err := os.Stat(finalPath); err != nil {
				t.Fatalf("final pack missing: %v", err)
			}
		})
	}
}
