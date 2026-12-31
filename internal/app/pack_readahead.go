package app

import (
	"errors"
	"io"
	"sync"
)

const (
	packReadAheadChunkSize = 256 << 10
	packReadAheadDepth     = 4
	packReadAheadMinBytes  = 256 << 10
)

var packReadAheadBufPool = sync.Pool{
	New: func() any { return make([]byte, packReadAheadChunkSize) },
}

type packReadAheadChunk struct {
	buf []byte
	n   int
	err error
}

// packReadAheadReader decouples a large entry's source reads (local archive
// decompression, filesystem, or S3 range streaming) from the pack writer's
// compression/write loop with a small bounded queue of fixed-size chunks.
type packReadAheadReader struct {
	rc        io.ReadCloser
	chunks    chan packReadAheadChunk
	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	buf    []byte
	off    int
	n      int
	err    error
	closed bool
}

func newPackReadAheadReader(rc io.ReadCloser) *packReadAheadReader {
	r := &packReadAheadReader{
		rc:     rc,
		chunks: make(chan packReadAheadChunk, packReadAheadDepth),
		done:   make(chan struct{}),
	}
	r.wg.Add(1)
	go r.run()
	return r
}

func (r *packReadAheadReader) run() {
	defer r.wg.Done()
	defer close(r.chunks)
	for {
		buf := packReadAheadBufPool.Get().([]byte)
		if cap(buf) < packReadAheadChunkSize {
			buf = make([]byte, packReadAheadChunkSize)
		} else {
			buf = buf[:packReadAheadChunkSize]
		}
		n, err := r.rc.Read(buf)
		if n > 0 {
			select {
			case r.chunks <- packReadAheadChunk{buf: buf, n: n}:
				buf = nil
			case <-r.done:
				putPackReadAheadBuf(buf)
				return
			}
		} else if buf != nil {
			putPackReadAheadBuf(buf)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			select {
			case r.chunks <- packReadAheadChunk{err: err}:
			case <-r.done:
			}
			return
		}
	}
}

func putPackReadAheadBuf(buf []byte) {
	if buf == nil {
		return
	}
	packReadAheadBufPool.Put(buf[:packReadAheadChunkSize])
}

func (r *packReadAheadReader) releaseBuf() {
	if r.buf != nil {
		putPackReadAheadBuf(r.buf)
		r.buf = nil
	}
	r.off = 0
	r.n = 0
}

func (r *packReadAheadReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for r.off >= r.n {
		r.releaseBuf()
		if r.err != nil {
			return 0, r.err
		}
		if r.closed {
			return 0, io.ErrClosedPipe
		}
		select {
		case chunk, ok := <-r.chunks:
			if !ok {
				r.err = io.EOF
				return 0, io.EOF
			}
			if chunk.err != nil {
				r.err = chunk.err
				return 0, chunk.err
			}
			r.buf, r.off, r.n = chunk.buf, 0, chunk.n
		case <-r.done:
			if r.closed {
				return 0, io.ErrClosedPipe
			}
		}
	}
	n := copy(p, r.buf[r.off:r.n])
	r.off += n
	if r.off >= r.n {
		r.releaseBuf()
	}
	return n, nil
}

func (r *packReadAheadReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
		r.closed = true
		close(r.done)
		r.releaseBuf()
		if r.rc != nil {
			err = r.rc.Close()
		}
		r.wg.Wait()
	})
	return err
}

func wrapPackReadAhead(rc io.ReadCloser, size int64) io.ReadCloser {
	if rc == nil {
		return nil
	}
	if _, ok := rc.(io.Seeker); ok {
		return rc
	}
	if size >= 0 && size < packReadAheadMinBytes {
		return rc
	}
	return newPackReadAheadReader(rc)
}
