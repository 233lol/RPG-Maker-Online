package app

import (
	"archive/zip"
	"bytes"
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
