package app

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"testing"
)

func makeSaveZipForFuzz(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func FuzzWalkSaveZip(f *testing.F) {
	f.Add(makeSaveZipForFuzz(f, map[string]string{
		"file1.rpgsave":            "save one",
		"config.rpgsave":           "config",
		"../escape.rpgsave":        "bad",
		"__MACOSX/._file1.rpgsave": "junk",
	}))
	f.Add(makeSaveZipForFuzz(f, map[string]string{"file1.rpgsave": "x"}))
	f.Add([]byte{})
	f.Add([]byte("PK\x03\x04"))
	f.Add([]byte("not a zip"))
	const maxFile = int64(64 << 10)
	const maxTotal = int64(128 << 10)
	f.Fuzz(func(t *testing.T, data []byte) {
		var seen []string
		skipped, err := walkSaveZip(bytes.NewReader(data), int64(len(data)), maxFile, maxTotal, func(e zipSaveEntry) error {
			if !validSaveName(e.Name) {
				t.Fatalf("callback got invalid save name %q", e.Name)
			}
			if int64(len(e.Data)) > maxFile || int64(len(e.Data)) > maxTotal {
				t.Fatalf("callback got oversized data: %d", len(e.Data))
			}
			seen = append(seen, e.Name)
			return nil
		})
		if err != nil {
			return
		}
		if len(seen)+len(skipped) > 0 && len(seen) > 200 {
			t.Fatalf("accepted too many entries: %d", len(seen))
		}
	})
}

type fuzzPackSource []byte

func (s fuzzPackSource) Identity() string { return "fuzz" }
func (s fuzzPackSource) CacheVersion(context.Context) (string, error) {
	return fmt.Sprintf("%d", len(s)), nil
}
func (s fuzzPackSource) ReadMeta(context.Context) (packSourceMeta, error) {
	return packSourceMeta{Size: int64(len(s)), ETag: "fuzz"}, nil
}
func (s fuzzPackSource) OpenRange(_ context.Context, off, length int64) (io.ReadCloser, error) {
	if off < 0 || off > int64(len(s)) {
		return nil, io.EOF
	}
	if length < 0 || off+length > int64(len(s)) {
		length = int64(len(s)) - off
	}
	return io.NopCloser(bytes.NewReader(s[off : off+length])), nil
}
func (s fuzzPackSource) CacheFiles() bool      { return false }
func (s fuzzPackSource) ReadAheadBlocks() bool { return false }

func FuzzDirectArchiveIndexes(f *testing.F) {
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, err := zw.Create("www/index.html")
	if err != nil {
		f.Fatal(err)
	}
	_, _ = w.Write([]byte("<html></html>"))
	if err := zw.Close(); err != nil {
		f.Fatal(err)
	}
	f.Add(zbuf.Bytes())

	var tbuf bytes.Buffer
	tw := tar.NewWriter(&tbuf)
	if err := tw.WriteHeader(&tar.Header{Name: "www/index.html", Mode: 0o644, Size: 13, Typeflag: tar.TypeReg}); err != nil {
		f.Fatal(err)
	}
	_, _ = tw.Write([]byte("<html></html>"))
	if err := tw.Close(); err != nil {
		f.Fatal(err)
	}
	f.Add(tbuf.Bytes())
	const sample7z = "N3q8ryccAAR7IT/OEQAAAAAAAABqAAAAAAAAAOVlZDgBAAw8aHRtbD48L2h0bWw+AAEEBgABCREABwsBAAEhIQEADA0ACAoBH4cbYAAABQEZDAAAAAAAAAAAAAAAABEfAHcAdwB3AC8AaQBuAGQAZQB4AC4AaAB0AG0AbAAAABkEAAAAABQKAQD+On0Bb5fdARUGAQAggKSBAAA="
	if sevenZ, err := base64.StdEncoding.DecodeString(sample7z); err == nil {
		f.Add(sevenZ)
	}
	f.Add([]byte{})
	f.Add([]byte("PK\\x03\\x04"))
	f.Fuzz(func(t *testing.T, data []byte) {
		src := fuzzPackSource(data)
		if idx, err := loadZipIndexUncached(context.Background(), src); err == nil {
			if len(idx.Entries) == 0 {
				t.Fatalf("zip index has no entries")
			}
		}
		if idx, err := loadTarIndexUncached(context.Background(), src); err == nil {
			if len(idx.Entries) == 0 {
				t.Fatalf("tar index has no entries")
			}
		}
		if idx, err := load7zIndexUncached(context.Background(), src); err == nil {
			if len(idx.Entries) == 0 {
				t.Fatalf("7z index has no entries")
			}
		}
	})
}
