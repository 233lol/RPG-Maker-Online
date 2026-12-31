package packfmt

import (
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestZstdEncoderPoolReusesAndStaysBounded(t *testing.T) {
	ResetZstdEncoderPool()
	defer ResetZstdEncoderPool()

	cfg := ZstdEncoderConfig{Level: zstd.SpeedFastest, WindowSize: 1 << 16}
	first, err := AcquireZstdEncoder(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ReleaseZstdEncoder(first, cfg)
	reused, err := AcquireZstdEncoder(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if reused != first {
		t.Fatal("released encoder was not reused for matching configuration")
	}
	ReleaseZstdEncoder(reused, cfg)

	// Acquire more encoders than the idle cache can hold, then return all of
	// them. The pool must cap both the retained encoder count and key count.
	ResetZstdEncoderPool()
	var encoders []*zstd.Encoder
	for i := 0; i < maxPooledZstdEncoders+4; i++ {
		enc, err := AcquireZstdEncoder(cfg)
		if err != nil {
			t.Fatal(err)
		}
		encoders = append(encoders, enc)
	}
	for _, enc := range encoders {
		ReleaseZstdEncoder(enc, cfg)
	}
	zstdEncoderPool.mu.Lock()
	total := zstdEncoderPool.total
	keys := len(zstdEncoderPool.entries)
	zstdEncoderPool.mu.Unlock()
	if total > maxPooledZstdEncoders {
		t.Fatalf("pool retained %d encoders, limit %d", total, maxPooledZstdEncoders)
	}
	if keys > maxPooledZstdEncoderKeys {
		t.Fatalf("pool retained %d keys, limit %d", keys, maxPooledZstdEncoderKeys)
	}

	// Releasing distinct configurations must not grow the key map without
	// bound.
	for i := 0; i < maxPooledZstdEncoderKeys+4; i++ {
		other := ZstdEncoderConfig{Level: zstd.SpeedFastest, WindowSize: 1 << (16 + i%8)}
		enc, err := AcquireZstdEncoder(other)
		if err != nil {
			t.Fatal(err)
		}
		ReleaseZstdEncoder(enc, other)
	}
	zstdEncoderPool.mu.Lock()
	total = zstdEncoderPool.total
	keys = len(zstdEncoderPool.entries)
	zstdEncoderPool.mu.Unlock()
	if total > maxPooledZstdEncoders {
		t.Fatalf("pool retained %d encoders after key churn, limit %d", total, maxPooledZstdEncoders)
	}
	if keys > maxPooledZstdEncoderKeys {
		t.Fatalf("pool retained %d keys after churn, limit %d", keys, maxPooledZstdEncoderKeys)
	}
}
