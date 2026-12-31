package app

import (
	"archive/tar"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"sort"
	"strconv"
)

// Direct .tar support: scan headers with a bounded random-access window
// (skipping file data via Seek) and reuse the pack index/read path because a
// regular tar entry is simply a raw byte range in the archive file.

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
	n := r.size - at
	if n > r.chunk {
		n = r.chunk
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
				window.chunk = 16 << 10
				defer f.Close()
			} else {
				f.Close()
			}
		}
	}
	tr := tar.NewReader(window)
	entriesByName := make(map[string]packEntry, 256)
	var hashBuf []byte
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, normalizeIndexError(err)
		}
		dataOff := window.pos
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, ok := normalizePackEntryName(hdr.Name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		if hdr.Size < 0 || dataOff < 0 || dataOff > meta.Size || hdr.Size > meta.Size-dataOff {
			return nil, errPackCorrupt
		}
		modTime := int64(0)
		if !hdr.ModTime.IsZero() {
			modTime = hdr.ModTime.Unix()
		}
		// Tar has no per-file CRC; fold archive identity + path + size into the
		// existing CRC slot so ETags change when the archive is replaced.
		hashBuf = hashBuf[:0]
		hashBuf = append(hashBuf, meta.ETag...)
		hashBuf = append(hashBuf, '|')
		hashBuf = append(hashBuf, clean...)
		hashBuf = append(hashBuf, '|')
		hashBuf = strconv.AppendInt(hashBuf, hdr.Size, 10)
		etagHash := crc32.ChecksumIEEE(hashBuf)
		entriesByName[clean] = packEntry{
			Name:     clean,
			Method:   packMethodStore,
			Offset:   dataOff,
			CompSize: hdr.Size,
			Size:     hdr.Size,
			CRC32:    etagHash,
			ModTime:  modTime,
		}
	}
	if len(entriesByName) == 0 {
		return nil, errPackFormat
	}
	entries := make([]packEntry, 0, len(entriesByName))
	var nameBytes int64
	for _, e := range entriesByName {
		entries = append(entries, e)
		nameBytes += int64(len(e.Name))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	rawBytes := int64(len(entries))*64 + nameBytes
	if rawBytes < 1 {
		rawBytes = 1
	}
	return &packIndex{Entries: entries, Meta: meta, RawBytes: rawBytes}, nil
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
