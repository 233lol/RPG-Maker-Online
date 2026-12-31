package packfmt

import (
	"io"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// ZstdEncoderConfig describes a reusable zstd encoder. The pool key is the
// effective encoder level, window size and dictionary bytes, so encoders are
// only shared between writes with identical settings.
type ZstdEncoderConfig struct {
	Level      zstd.EncoderLevel
	WindowSize int
	Dict       []byte
}

const (
	// maxPooledZstdEncoders and maxPooledZstdEncoderKeys bound the idle
	// encoder cache. zstd encoders own multi-megabyte history tables, so the
	// pool keeps only a small number of recent configurations (typically the
	// default worker count for the current game dictionary) and closes older
	// ones to keep idle memory bounded.
	maxPooledZstdEncoders    = 16
	maxPooledZstdEncoderKeys = 8
)

type zstdEncoderPoolKey struct {
	level  zstd.EncoderLevel
	window int
	dict   string
}

type zstdEncoderPoolEntry struct {
	key      zstdEncoderPoolKey
	encoders []*zstd.Encoder
	lastUsed uint64
}

type zstdEncoderPoolState struct {
	mu      sync.Mutex
	entries map[zstdEncoderPoolKey]*zstdEncoderPoolEntry
	total   int
	clock   uint64
}

var zstdEncoderPool = zstdEncoderPoolState{}

func zstdEncoderPoolKeyFor(cfg ZstdEncoderConfig) zstdEncoderPoolKey {
	return zstdEncoderPoolKey{
		level:  cfg.Level,
		window: cfg.WindowSize,
		dict:   string(cfg.Dict),
	}
}

func zstdEncoderOptionsFor(cfg ZstdEncoderConfig) []zstd.EOption {
	window := cfg.WindowSize
	if window <= 0 {
		window = int(zstd.MinWindowSize)
	}
	opts := []zstd.EOption{
		zstd.WithEncoderLevel(cfg.Level),
		zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(window),
	}
	if len(cfg.Dict) > 0 {
		opts = append(opts, zstd.WithEncoderDict(cfg.Dict))
	}
	return opts
}

// AcquireZstdEncoder returns an idle encoder matching cfg when one is
// available, otherwise it creates a new encoder. Callers that want the
// encoder to be reused must return it with ReleaseZstdEncoder instead of
// calling Close directly. Each acquired encoder is exclusively owned until
// released.
func AcquireZstdEncoder(cfg ZstdEncoderConfig) (*zstd.Encoder, error) {
	key := zstdEncoderPoolKeyFor(cfg)
	zstdEncoderPool.mu.Lock()
	if entry := zstdEncoderPool.entries[key]; entry != nil && len(entry.encoders) > 0 {
		last := len(entry.encoders) - 1
		enc := entry.encoders[last]
		entry.encoders[last] = nil
		entry.encoders = entry.encoders[:last]
		zstdEncoderPool.clock++
		entry.lastUsed = zstdEncoderPool.clock
		zstdEncoderPool.total--
		zstdEncoderPool.mu.Unlock()
		return enc, nil
	}
	zstdEncoderPool.mu.Unlock()
	return zstd.NewWriter(io.Discard, zstdEncoderOptionsFor(cfg)...)
}

// ReleaseZstdEncoder returns an unused encoder to the bounded pool. If the
// pool is full or the configuration was evicted, the encoder is closed instead.
func ReleaseZstdEncoder(enc *zstd.Encoder, cfg ZstdEncoderConfig) {
	if enc == nil {
		return
	}
	key := zstdEncoderPoolKeyFor(cfg)
	var toClose []*zstd.Encoder
	zstdEncoderPool.mu.Lock()
	if zstdEncoderPool.entries == nil {
		zstdEncoderPool.entries = map[zstdEncoderPoolKey]*zstdEncoderPoolEntry{}
	}
	entry := zstdEncoderPool.entries[key]
	if entry == nil && len(zstdEncoderPool.entries) >= maxPooledZstdEncoderKeys {
		var oldestKey zstdEncoderPoolKey
		var oldest *zstdEncoderPoolEntry
		for k, e := range zstdEncoderPool.entries {
			if oldest == nil || e.lastUsed < oldest.lastUsed {
				oldestKey, oldest = k, e
			}
		}
		if oldest != nil {
			toClose = append(toClose, oldest.encoders...)
			zstdEncoderPool.total -= len(oldest.encoders)
			delete(zstdEncoderPool.entries, oldestKey)
		}
	}
	if zstdEncoderPool.total >= maxPooledZstdEncoders {
		zstdEncoderPool.mu.Unlock()
		for _, old := range toClose {
			old.Close()
		}
		enc.Close()
		return
	}
	entry = zstdEncoderPool.entries[key]
	if entry == nil {
		entry = &zstdEncoderPoolEntry{key: key}
		zstdEncoderPool.entries[key] = entry
	}
	entry.encoders = append(entry.encoders, enc)
	zstdEncoderPool.clock++
	entry.lastUsed = zstdEncoderPool.clock
	zstdEncoderPool.total++
	zstdEncoderPool.mu.Unlock()
	for _, old := range toClose {
		old.Close()
	}
}

// ResetZstdEncoderPool closes all idle encoders. It exists for tests and for
// explicitly releasing retained memory; active encoders are unaffected and
// will simply be closed when released after the reset.
func ResetZstdEncoderPool() {
	var toClose []*zstd.Encoder
	zstdEncoderPool.mu.Lock()
	for _, entry := range zstdEncoderPool.entries {
		toClose = append(toClose, entry.encoders...)
	}
	zstdEncoderPool.entries = map[zstdEncoderPoolKey]*zstdEncoderPoolEntry{}
	zstdEncoderPool.total = 0
	zstdEncoderPool.mu.Unlock()
	for _, enc := range toClose {
		enc.Close()
	}
}
