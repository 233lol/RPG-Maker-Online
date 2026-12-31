package app

import (
	"context"
	"errors"
	"io"
	"os"
)

// Direct .tar support: scan headers with a bounded random-access window
// (skipping file data via Seek) and reuse the pack index/read path because a
// regular tar entry is simply a raw byte range in the archive file.

const (
	tarLocalHeaderChunk       = 16 << 10
	tarRemoteHeaderSmallChunk = 4 << 10
	tarRemoteHeaderGap        = 256 << 10
)

type tarWindowReader struct {
	ctx      context.Context
	src      packSource
	size     int64
	pos      int64
	chunk    int64
	buf      []byte
	bufStart int64
	bufEnd   int64
	// ra is an optional already-open local file used to scan headers with
	// fewer syscalls and smaller reads than the general range-source path.
	ra io.ReaderAt
}

func newTarWindowReader(ctx context.Context, src packSource, size int64) *tarWindowReader {
	return &tarWindowReader{
		ctx: ctx, src: src, size: size,
		chunk: packIndexChunkSize,
	}
}

func (r *tarWindowReader) fetch(at int64) error {
	if at >= r.size {
		return io.EOF
	}
	chunk := r.chunk
	if r.ra == nil && (r.bufEnd == 0 || (at > r.bufEnd && at-r.bufEnd > tarRemoteHeaderGap)) {
		// A large file payload was skipped; fetch only a small header window
		// instead of transferring a full 1 MiB range for an isolated header.
		chunk = tarRemoteHeaderSmallChunk
	}
	n := r.size - at
	if n > chunk {
		n = chunk
	}
	if cap(r.buf) < int(n) {
		r.buf = make([]byte, n)
	} else {
		r.buf = r.buf[:n]
	}
	if r.ra != nil {
		read, err := r.ra.ReadAt(r.buf, at)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errPackCorrupt
			}
			return err
		}
		if int64(read) != n {
			return errPackCorrupt
		}
	} else {
		rc, err := r.src.OpenRange(r.ctx, at, n)
		if err != nil {
			return err
		}
		_, readErr := io.ReadFull(rc, r.buf)
		closeErr := rc.Close()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				return errPackCorrupt
			}
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	r.bufStart = at
	r.bufEnd = at + n
	return nil
}

func (r *tarWindowReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.size {
		return 0, io.EOF
	}
	if r.pos < r.bufStart || r.pos >= r.bufEnd {
		if err := r.fetch(r.pos); err != nil {
			return 0, err
		}
	}
	off := r.pos - r.bufStart
	avail := r.bufEnd - r.pos
	n := int64(len(p))
	if n > avail {
		n = avail
	}
	copy(p[:n], r.buf[off:off+n])
	r.pos += n
	return int(n), nil
}

// Seek lets archive/tar skip file payloads by advancing the window position
// without reading the skipped bytes from local/S3 storage.
func (r *tarWindowReader) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = r.pos + offset
	case io.SeekEnd:
		target = r.size + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if target < 0 {
		return 0, errors.New("negative seek position")
	}
	r.pos = target
	return target, nil
}

func tarCacheKey(ver string) string { return "tar|" + ver }

func loadTarIndex(ctx context.Context, src packSource, cache *packRuntimeCache) (*packIndex, error) {
	ver, err := src.CacheVersion(ctx)
	if err != nil {
		return nil, err
	}
	key := tarCacheKey(ver)
	if cache == nil || cache.indexes == nil {
		return loadTarIndexUncached(ctx, src)
	}
	if idx, ok := cache.indexes.Get(key); ok {
		return idx, nil
	}
	return cache.indexFlight.Do(key, func() (*packIndex, error) {
		if idx, ok := cache.indexes.Get(key); ok {
			return idx, nil
		}
		idx, err := loadTarIndexUncached(ctx, src)
		if err != nil {
			return nil, err
		}
		cache.indexes.Put(key, idx, packIndexCacheCost(idx))
		return idx, nil
	})
}

func loadTarIndexUncached(ctx context.Context, src packSource) (*packIndex, error) {
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		return nil, err
	}
	if meta.Size < 512 {
		return nil, errPackFormat
	}
	window := newTarWindowReader(ctx, src, meta.Size)
	if ls, ok := src.(*localPackSource); ok {
		if f, openErr := os.Open(ls.path); openErr == nil {
			st, statErr := f.Stat()
			if statErr == nil && st.Mode().IsRegular() && st.Size() == meta.Size {
				window.ra = f
				window.chunk = tarLocalHeaderChunk
				defer f.Close()
			} else {
				f.Close()
			}
		}
	}
	return loadTarIndexUncachedFromWindow(ctx, window, meta)
}

func newTarGameFS(src packSource, cache *packRuntimeCache, webPrefix string, cachedFileLimit int64) *packGameFS {
	webPrefix = normalizeObjectPrefix(webPrefix)
	gfs := &packGameFS{
		src: src, cache: cache, webPrefix: webPrefix,
		identity:        "tar|" + src.Identity() + "|" + webPrefix,
		cachedFileLimit: cachedFileLimit,
	}
	gfs.loadIndexFunc = func(ctx context.Context) (*packIndex, error) {
		return loadTarIndex(ctx, src, cache)
	}
	return gfs
}
