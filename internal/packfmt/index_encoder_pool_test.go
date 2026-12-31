package packfmt

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestFinalizeReleasesIndexEncoderToPool(t *testing.T) {
	ResetZstdEncoderPool()
	defer ResetZstdEncoderPool()
	out := filepath.Join(t.TempDir(), "index-pool.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	for i := 0; i < 20; i++ {
		name := "www/data/Map" + string(rune('A'+i)) + ".json"
		if err := w.Add(name, mt, 2, strings.NewReader("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rawSize := int64(len(EncodeIndex(w.Entries)))
	key := zstdEncoderPoolKeyFor(ZstdEncoderConfig{
		Level:      zstd.SpeedFastest,
		WindowSize: encoderWindowSize(rawSize, 0),
	})
	zstdEncoderPool.mu.Lock()
	entry := zstdEncoderPool.entries[key]
	cached := entry != nil && len(entry.encoders) > 0
	zstdEncoderPool.mu.Unlock()
	if !cached {
		t.Fatal("index encoder was not returned to the shared pool")
	}
}
