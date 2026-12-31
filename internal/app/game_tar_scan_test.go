package app

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDirectTarFixture(t *testing.T, format tar.Format, entries []struct {
	name string
	data []byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{
			Name: e.name, Mode: 0o644, Size: int64(len(e.data)),
			ModTime: time.Unix(1700000000, 0), Format: format,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTarDirectScannerFormats(t *testing.T) {
	longBase := strings.Repeat("long_directory_name_", 5)
	longName := longBase + "/www/index.html"
	entries := []struct {
		name string
		data []byte
	}{
		{"www/index.html", []byte("<html>base</html>")},
		{"www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';")},
		{longName, []byte("<html>pax/gnu long</html>")},
	}
	for _, tc := range []struct {
		name   string
		format tar.Format
	}{
		{"USTAR", tar.FormatUSTAR},
		{"PAX", tar.FormatPAX},
		{"GNU", tar.FormatGNU},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := writeDirectTarFixture(t, tc.format, entries)
			src := &fakePackSource{data: raw}
			idx, err := loadTarIndexUncached(context.Background(), src)
			if err != nil {
				t.Fatalf("loadTarIndexUncached: %v", err)
			}
			if len(idx.Entries) != len(entries) {
				t.Fatalf("entries = %d, want %d", len(idx.Entries), len(entries))
			}
			gfs := newTarGameFS(src, nil, "", 0)
			for _, e := range entries {
				got, ok := idx.Lookup(e.name)
				if !ok || got.Size != int64(len(e.data)) {
					t.Fatalf("entry %q = %+v ok=%v", e.name, got, ok)
				}
				data, err := gfs.ReadFile(context.Background(), e.name, 1<<20)
				if err != nil || !bytes.Equal(data, e.data) {
					t.Fatalf("read %q len=%d err=%v", e.name, len(data), err)
				}
			}
		})
	}
}

type tarRangeCountingSource struct {
	*localPackSource
	bytesFetched int64
	opens        int
}

func (s *tarRangeCountingSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	rc, err := s.localPackSource.OpenRange(ctx, off, length)
	if err != nil {
		return nil, err
	}
	s.opens++
	if length < 0 {
		length = 1 << 30
	}
	s.bytesFetched += length
	return rc, nil
}

func TestTarDirectRemoteSkipsLargeGapsWithSmallHeaderRanges(t *testing.T) {
	large := bytes.Repeat([]byte("x"), 2<<20)
	entries := []struct {
		name string
		data []byte
	}{
		{"www/a.bin", large},
		{"www/b.bin", large},
		{"www/c.bin", large},
	}
	raw := writeDirectTarFixture(t, tar.FormatUSTAR, entries)
	path := filepath.Join(t.TempDir(), "remote.tar")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	src := &tarRangeCountingSource{localPackSource: newLocalPackSource(path)}
	idx, err := loadTarIndexUncached(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != len(entries) {
		t.Fatalf("entries = %d, want %d", len(idx.Entries), len(entries))
	}
	// Old behavior fetched 1 MiB per isolated header (~3 MiB). The adaptive
	// remote reader should fetch small header windows after skipped payloads.
	if src.bytesFetched > 256<<10 {
		t.Fatalf("remote tar scan fetched %d bytes for %d headers, want <= 256 KiB", src.bytesFetched, len(entries))
	}
}
