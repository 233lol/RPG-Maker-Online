package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudsoda/go-smb2"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/httpcache"
)

type smbBackendConfig struct {
	Host     string
	Port     int
	Share    string
	BasePath string
	Username string
	Password string
	Domain   string
}

func (c smbBackendConfig) port() int {
	if c.Port > 0 {
		return c.Port
	}
	return 445
}

func (c smbBackendConfig) validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("SMB 服务器地址不能为空")
	}
	if strings.TrimSpace(c.Share) == "" {
		return errors.New("SMB 共享名不能为空")
	}
	if c.Port < 0 || c.Port > 65535 {
		return errors.New("SMB 端口无效")
	}
	if strings.TrimSpace(c.Username) == "" {
		return errors.New("SMB 用户名不能为空")
	}
	return nil
}

func (c smbBackendConfig) identity() string {
	return fmt.Sprintf("smb://%s@%s:%d/%s/%s", c.Username, c.Host, c.port(), c.Share, normalizeExtensionPath(c.BasePath))
}

type smbConn struct {
	conn    net.Conn
	session *smb2.Session
	share   *smb2.Share
}

func (c *smbConn) close() {
	if c == nil {
		return
	}
	if c.share != nil {
		_ = c.share.Umount()
	}
	if c.session != nil {
		_ = c.session.Logoff()
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

// smbService owns a small pool of authenticated SMB2 connections to one share.
// Each operation borrows one connection exclusively and returns it when done.
// slots bounds the total number of concurrent connections (idle + in-flight)
// so bursts of asset requests cannot exhaust sessions on the SMB server.
type smbService struct {
	cfg       smbBackendConfig
	backendID int64
	pool      chan *smbConn
	slots     chan struct{}

	mu     sync.Mutex
	closed bool

	// streamIdleTimeout cancels long-lived SMB file reads that stop making
	// progress so a slow or stalled client cannot hold a pooled connection
	// slot indefinitely. Zero disables the idle timeout.
	streamIdleTimeout time.Duration

	// dialFn overrides dialing in tests.
	dialFn func(ctx context.Context) (*smbConn, error)
}

const (
	defaultSMBPoolSize = config.DefaultSMBPoolSize
	maxSMBPoolSize     = config.MaxSMBPoolSize
)

var errSMBServiceClosed = fmt.Errorf("%w: SMB 存储后端已关闭", errStorageUnavailable)

func newSMBService(cfg smbBackendConfig, backendID int64, poolSize ...int) (*smbService, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	cfg.BasePath = normalizeExtensionPath(cfg.BasePath)
	limit := defaultSMBPoolSize
	if len(poolSize) > 0 && poolSize[0] > 0 {
		limit = poolSize[0]
	}
	if limit > maxSMBPoolSize {
		limit = maxSMBPoolSize
	}
	return &smbService{
		cfg:       cfg,
		backendID: backendID,
		pool:      make(chan *smbConn, limit),
		slots:     make(chan struct{}, limit),
	}, nil
}

func (s *smbService) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// close stops new acquisitions and closes every idle connection. Connections
// that are still checked out are closed when they are released, so reloading a
// backend cannot leak file descriptors.
func (s *smbService) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.pool == nil {
		s.mu.Unlock()
		return
	}
	var idle []*smbConn
	for {
		select {
		case c := <-s.pool:
			idle = append(idle, c)
		default:
			s.mu.Unlock()
			for _, c := range idle {
				c.close()
			}
			return
		}
	}
}

func (s *smbService) fullPath(rel string) string {
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	base := normalizeExtensionPath(s.cfg.BasePath)
	switch {
	case base == "" && rel == "":
		return "."
	case base == "":
		return rel
	case rel == "":
		return base
	default:
		return base + "/" + rel
	}
}

func smbNotStatus(err error, codes ...uint32) bool {
	var resp *smb2.ResponseError
	if !errors.As(err, &resp) {
		return false
	}
	for _, code := range codes {
		if resp.Code == code {
			return true
		}
	}
	return false
}

func smbIsNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errGameFileNotFound) {
		return true
	}
	// STATUS_OBJECT_NAME_NOT_FOUND, STATUS_OBJECT_PATH_NOT_FOUND,
	// STATUS_NO_SUCH_FILE, STATUS_NOT_FOUND.
	return smbNotStatus(err, 0xC0000034, 0xC000003A, 0xC000000F, 0xC0000225)
}

func classifySMBError(err error) error {
	if err == nil {
		return nil
	}
	if smbIsNotFound(err) {
		return errGameFileNotFound
	}
	return fmt.Errorf("%w: %v", errStorageUnavailable, err)
}

func (s *smbService) dial(ctx context.Context) (*smbConn, error) {
	addr := net.JoinHostPort(strings.TrimSpace(s.cfg.Host), strconv.Itoa(s.cfg.port()))
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, classifySMBError(err)
	}
	smbDialer := &smb2.Dialer{
		Initiator: &smb2.NTLMInitiator{
			User:     s.cfg.Username,
			Password: s.cfg.Password,
			Domain:   s.cfg.Domain,
		},
	}
	session, err := smbDialer.DialConn(ctx, conn, addr)
	if err != nil {
		_ = conn.Close()
		return nil, classifySMBError(err)
	}
	mountPath := `\\` + strings.TrimSpace(s.cfg.Host) + `\` + strings.TrimSpace(s.cfg.Share)
	share, err := session.Mount(mountPath)
	if err != nil {
		_ = session.Logoff()
		_ = conn.Close()
		return nil, classifySMBError(err)
	}
	return &smbConn{conn: conn, session: session, share: share}, nil
}

func (s *smbService) acquire(ctx context.Context) (*smbConn, error) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if s.isClosed() {
		<-s.slots
		return nil, errSMBServiceClosed
	}
	select {
	case c := <-s.pool:
		if s.isClosed() {
			c.close()
			<-s.slots
			return nil, errSMBServiceClosed
		}
		return c, nil
	default:
	}
	dial := s.dial
	if s.dialFn != nil {
		dial = s.dialFn
	}
	c, err := dial(ctx)
	if err != nil {
		<-s.slots
		return nil, err
	}
	if s.isClosed() {
		c.close()
		<-s.slots
		return nil, errSMBServiceClosed
	}
	return c, nil
}

func (s *smbService) release(c *smbConn, healthy bool) {
	if c == nil {
		return
	}
	if s.slots != nil {
		<-s.slots
	}
	if !healthy {
		c.close()
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		c.close()
		return
	}
	select {
	case s.pool <- c:
	default:
		c.close()
	}
	s.mu.Unlock()
}

func (s *smbService) withShare(ctx context.Context, fn func(share *smb2.Share) error) error {
	c, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	err = fn(c.share.WithContext(ctx))
	s.release(c, err == nil || smbIsNotFound(err))
	return classifySMBError(err)
}

// Check verifies TCP connectivity, authentication and share access.
func (s *smbService) Check(ctx context.Context) error {
	return s.withShare(ctx, func(share *smb2.Share) error {
		_, err := share.Stat(".")
		return err
	})
}

func (s *smbService) statRaw(ctx context.Context, rel string) (os.FileInfo, error) {
	var info os.FileInfo
	err := s.withShare(ctx, func(share *smb2.Share) error {
		st, err := share.Stat(s.fullPath(rel))
		if err != nil {
			return err
		}
		info = st
		return nil
	})
	return info, err
}

func smbFileETag(st os.FileInfo) string {
	var change time.Time
	if fs, ok := st.Sys().(*smb2.FileStat); ok && fs != nil {
		change = fs.ChangeTime
	}
	return httpcache.FileETagWithChange(st.ModTime(), st.Size(), change)
}

func smbGameFileInfo(st os.FileInfo) gameFileInfo {
	return gameFileInfo{Size: st.Size(), ModTime: st.ModTime(), ETag: smbFileETag(st)}
}

func (s *smbService) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	st, err := s.statRaw(ctx, rel)
	if err != nil {
		return gameFileInfo{}, err
	}
	if st.IsDir() {
		return gameFileInfo{}, errGameFileNotFound
	}
	return smbGameFileInfo(st), nil
}

func (s *smbService) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	entries := []gameDirEntry{}
	err := s.withShare(ctx, func(share *smb2.Share) error {
		infos, err := share.ReadDir(s.fullPath(rel))
		if err != nil {
			return err
		}
		for _, info := range infos {
			entry := gameDirEntry{Name: info.Name(), IsDir: info.IsDir()}
			if !entry.IsDir {
				entry.Size = info.Size()
				entry.ModTime = info.ModTime()
			}
			entries = append(entries, entry)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

type smbOpenedReader struct {
	io.Reader
	file        *smb2.File
	release     func(bool)
	closed      bool
	cancel      context.CancelFunc
	idle        *time.Timer
	idleTimeout time.Duration
	timedOut    *atomic.Bool
}

func newSMBStreamIdleTimer(timeout time.Duration, cancel context.CancelFunc, timedOut *atomic.Bool) *time.Timer {
	if timeout <= 0 {
		return nil
	}
	return time.AfterFunc(timeout, func() {
		timedOut.Store(true)
		cancel()
	})
}

func (r *smbOpenedReader) Read(p []byte) (int, error) {
	if r.idle != nil && r.idleTimeout > 0 {
		r.idle.Reset(r.idleTimeout)
	}
	n, err := r.Reader.Read(p)
	if r.idle != nil && r.idleTimeout > 0 {
		if r.timedOut != nil && r.timedOut.Load() {
			if err == nil {
				err = context.DeadlineExceeded
			}
		} else {
			r.idle.Reset(r.idleTimeout)
		}
	}
	return n, err
}

func (r *smbOpenedReader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	if r.idle != nil {
		r.idle.Stop()
	}
	err := r.file.Close()
	if r.cancel != nil {
		r.cancel()
	}
	healthy := err == nil && (r.timedOut == nil || !r.timedOut.Load())
	r.release(healthy)
	return err
}

// OpenRange opens a byte range from a file relative to the backend base path.
func (s *smbService) OpenRange(ctx context.Context, rel string, off, length int64) (io.ReadCloser, error) {
	rc, _, err := s.openRangeWithInfo(ctx, rel, off, length)
	return rc, err
}

func (s *smbService) openRangeWithInfo(ctx context.Context, rel string, off, length int64) (io.ReadCloser, gameFileInfo, error) {
	c, err := s.acquire(ctx)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	share := c.share.WithContext(streamCtx)
	fail := func(healthy bool, err error) (io.ReadCloser, gameFileInfo, error) {
		cancel()
		s.release(c, healthy)
		return nil, gameFileInfo{}, err
	}
	f, err := share.Open(s.fullPath(rel))
	if err != nil {
		return fail(smbIsNotFound(err), classifySMBError(err))
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fail(false, classifySMBError(err))
	}
	if st.IsDir() {
		_ = f.Close()
		return fail(true, errGameFileNotFound)
	}
	info := smbGameFileInfo(st)
	if off < 0 {
		off = 0
	}
	size := st.Size()
	if off > size {
		off = size
	}
	if length < 0 {
		length = size - off
	} else if off+length > size {
		length = size - off
	}
	if length == 0 {
		_ = f.Close()
		cancel()
		s.release(c, true)
		return io.NopCloser(strings.NewReader("")), info, nil
	}
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			_ = f.Close()
			return fail(false, classifySMBError(err))
		}
	}
	var reader io.Reader = f
	if length >= 0 {
		reader = io.LimitReader(f, length)
	}
	timedOut := &atomic.Bool{}
	idle := newSMBStreamIdleTimer(s.streamIdleTimeout, cancel, timedOut)
	return &smbOpenedReader{
		Reader:      reader,
		file:        f,
		cancel:      cancel,
		idle:        idle,
		idleTimeout: s.streamIdleTimeout,
		timedOut:    timedOut,
		release: func(healthy bool) {
			s.release(c, healthy)
		},
	}, info, nil
}

func (s *smbService) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	c, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	share := c.share.WithContext(ctx)
	f, err := share.Open(s.fullPath(rel))
	if err != nil {
		s.release(c, smbIsNotFound(err))
		return nil, classifySMBError(err)
	}
	healthy := true
	defer func() {
		_ = f.Close()
		s.release(c, healthy)
	}()
	st, err := f.Stat()
	if err != nil {
		healthy = false
		return nil, classifySMBError(err)
	}
	if st.IsDir() {
		return nil, errGameFileNotFound
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		healthy = false
		return nil, classifySMBError(err)
	}
	return data, nil
}

// readFileForServing opens and stats a file once, reading its body only when
// it fits within limit. It avoids the extra Stat + reopen round trips of
// calling Stat and ReadFile separately on every served asset.
func (s *smbService) readFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	c, err := s.acquire(ctx)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	share := c.share.WithContext(ctx)
	f, err := share.Open(s.fullPath(rel))
	if err != nil {
		s.release(c, smbIsNotFound(err))
		return nil, gameFileInfo{}, classifySMBError(err)
	}
	healthy := true
	defer func() {
		_ = f.Close()
		s.release(c, healthy)
	}()
	st, err := f.Stat()
	if err != nil {
		healthy = false
		return nil, gameFileInfo{}, classifySMBError(err)
	}
	if st.IsDir() {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	info := smbGameFileInfo(st)
	if limit <= 0 || info.Size > limit {
		return nil, info, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size+1))
	if err != nil {
		healthy = false
		return nil, info, classifySMBError(err)
	}
	if int64(len(data)) != info.Size {
		return nil, info, fmt.Errorf("%w: file size changed while reading", errStorageUnavailable)
	}
	return data, info, nil
}

// Upload creates parent directories and writes content to rel (backend-relative).
// Content is staged to a temporary sibling and atomically renamed only after the
// whole stream has been written, so failures never truncate the live object.
func (s *smbService) Upload(ctx context.Context, rel string, r io.Reader, size int64) error {
	c, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	healthy := true
	defer func() { s.release(c, healthy) }()
	share := c.share.WithContext(ctx)
	full := s.fullPath(rel)
	if dir := parentSMBPath(full); dir != "" && dir != "." {
		if err := share.MkdirAll(dir, 0o755); err != nil {
			healthy = smbIsNotFound(err)
			return classifySMBError(err)
		}
	}
	tmpRel := strings.TrimSuffix(rel, "/") + ".rmo-upload-" + randomToken(8)
	tmpFull := s.fullPath(tmpRel)
	f, err := share.OpenFile(tmpFull, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		healthy = smbIsNotFound(err)
		return classifySMBError(err)
	}
	cleanupTemp := func() {
		if removeErr := share.Remove(tmpFull); removeErr != nil && !smbIsNotFound(removeErr) {
			// Best effort; the staging file is unique and can be cleaned up later.
		}
	}
	_, copyErr := io.Copy(f, r)
	closeErr := f.Close()
	if copyErr != nil {
		healthy = false
		cleanupTemp()
		return copyErr
	}
	if closeErr != nil {
		healthy = false
		cleanupTemp()
		return closeErr
	}
	if err := share.Rename(tmpFull, full); err != nil {
		healthy = smbIsNotFound(err)
		cleanupTemp()
		return classifySMBError(err)
	}
	_ = size
	return nil
}

func parentSMBPath(p string) string {
	p = strings.Trim(p, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// smbFile is the subset of *smb2.File used by smbOutputFile, allowing unit
// tests to exercise buffering and offset semantics in memory.
type smbFile interface {
	WriteAt(p []byte, off int64) (int, error)
	ReadAt(p []byte, off int64) (int, error)
	Seek(offset int64, whence int) (int64, error)
	Truncate(size int64) error
	Sync() error
	Close() error
}

const smbOutputBufferSize = 1 << 20

// smbOutputFile is a seekable remote file used as a direct pack writer output.
// It holds one SMB connection until Close so Write/WriteAt/Seek/Truncate can
// be used in any order without reopening the share. Sequential Write calls
// are batched into 1 MiB chunks so pack writers that emit one small write per
// entry do not incur one synchronous SMB round trip per file.
type smbOutputFile struct {
	svc    *smbService
	c      *smbConn
	f      smbFile
	buf    []byte
	pos    int64
	closed bool
	failed bool
}

func (f *smbOutputFile) noteErr(err error) error {
	if err != nil {
		f.failed = true
		return classifySMBError(err)
	}
	return nil
}

func (f *smbOutputFile) flush() error {
	if len(f.buf) == 0 {
		return nil
	}
	start := f.pos - int64(len(f.buf))
	n, err := f.f.WriteAt(f.buf, start)
	if err != nil {
		return f.noteErr(err)
	}
	if n != len(f.buf) {
		return f.noteErr(io.ErrShortWrite)
	}
	f.buf = f.buf[:0]
	return nil
}

func (f *smbOutputFile) Write(p []byte) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	total := 0
	for len(p) > 0 {
		if len(f.buf) == 0 && len(p) >= smbOutputBufferSize {
			n, err := f.f.WriteAt(p, f.pos)
			if n > 0 {
				f.pos += int64(n)
				total += n
			}
			if err != nil {
				return total, f.noteErr(err)
			}
			if n != len(p) {
				return total, f.noteErr(io.ErrShortWrite)
			}
			p = p[n:]
			continue
		}
		if f.buf == nil {
			f.buf = make([]byte, 0, smbOutputBufferSize)
		}
		space := smbOutputBufferSize - len(f.buf)
		take := len(p)
		if take > space {
			take = space
		}
		f.buf = append(f.buf, p[:take]...)
		f.pos += int64(take)
		total += take
		p = p[take:]
		if len(f.buf) >= smbOutputBufferSize {
			if err := f.flush(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (f *smbOutputFile) ReadAt(p []byte, off int64) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	if err := f.flush(); err != nil {
		return 0, err
	}
	n, err := f.f.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, f.noteErr(err)
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *smbOutputFile) WriteAt(p []byte, off int64) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	if err := f.flush(); err != nil {
		return 0, err
	}
	n, err := f.f.WriteAt(p, off)
	if err != nil {
		return n, f.noteErr(err)
	}
	return n, nil
}

func (f *smbOutputFile) Seek(offset int64, whence int) (int64, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	if err := f.flush(); err != nil {
		return 0, err
	}
	var pos int64
	switch whence {
	case io.SeekStart:
		pos = offset
	case io.SeekCurrent:
		pos = f.pos + offset
	case io.SeekEnd:
		end, err := f.f.Seek(0, io.SeekEnd)
		if err != nil {
			return 0, f.noteErr(err)
		}
		pos = end + offset
	default:
		return 0, f.noteErr(os.ErrInvalid)
	}
	f.pos = pos
	return pos, nil
}

func (f *smbOutputFile) Truncate(size int64) error {
	if f.closed {
		return os.ErrClosed
	}
	if err := f.flush(); err != nil {
		return err
	}
	if err := f.f.Truncate(size); err != nil {
		return f.noteErr(err)
	}
	return nil
}

func (f *smbOutputFile) Sync() error {
	if f.closed {
		return os.ErrClosed
	}
	if err := f.flush(); err != nil {
		return err
	}
	if err := f.f.Sync(); err != nil {
		return f.noteErr(err)
	}
	return nil
}

func (f *smbOutputFile) close(releaseHealthy bool) error {
	if f.closed {
		return nil
	}
	f.closed = true
	err := f.f.Close()
	if err != nil {
		f.failed = true
		err = classifySMBError(err)
	}
	f.svc.release(f.c, releaseHealthy && !f.failed && err == nil)
	f.c = nil
	f.f = nil
	f.buf = nil
	return err
}

func (f *smbOutputFile) Close() error {
	if f.closed {
		return nil
	}
	flushErr := f.flush()
	closeErr := f.close(true)
	if flushErr != nil {
		return flushErr
	}
	return closeErr
}

// CloseDiscard drops any buffered sequential writes and closes the file
// without flushing, used when an aborted pack should not upload partial data.
func (f *smbOutputFile) CloseDiscard() error {
	if f.closed {
		return nil
	}
	f.buf = f.buf[:0]
	return f.close(false)
}

// OpenOutput opens or creates rel for random-access writing. The returned
// file owns its SMB connection until Close.
func (s *smbService) OpenOutput(ctx context.Context, rel string) (*smbOutputFile, error) {
	c, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	share := c.share.WithContext(ctx)
	full := s.fullPath(rel)
	if dir := parentSMBPath(full); dir != "" && dir != "." {
		if err := share.MkdirAll(dir, 0o755); err != nil {
			s.release(c, smbIsNotFound(err))
			return nil, classifySMBError(err)
		}
	}
	f, err := share.OpenFile(full, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		s.release(c, smbIsNotFound(err))
		return nil, classifySMBError(err)
	}
	return &smbOutputFile{svc: s, c: c, f: f}, nil
}

func (s *smbService) Remove(ctx context.Context, rel string) error {
	err := s.withShare(ctx, func(share *smb2.Share) error {
		err := share.Remove(s.fullPath(rel))
		if smbIsNotFound(err) {
			return nil
		}
		return err
	})
	return err
}

func (s *smbService) Rename(ctx context.Context, oldRel, newRel string) error {
	return s.withShare(ctx, func(share *smb2.Share) error {
		// go-smb2 uses SMB2 FileRenameInformation with ReplaceIfExists, which
		// atomically replaces the destination on the server. Never remove the
		// destination first: a failed rename would otherwise lose its content.
		return share.Rename(s.fullPath(oldRel), s.fullPath(newRel))
	})
}

// RemoveAll recursively removes a file or directory relative to the share root
// (respecting the backend base path).
func (s *smbService) RemoveAll(ctx context.Context, rel string) error {
	return s.withShare(ctx, func(share *smb2.Share) error {
		err := share.RemoveAll(s.fullPath(rel))
		if smbIsNotFound(err) {
			return nil
		}
		return err
	})
}

// MkdirAll creates a directory tree relative to the share root (respecting the
// backend base path).
func (s *smbService) MkdirAll(ctx context.Context, rel string) error {
	return s.withShare(ctx, func(share *smb2.Share) error {
		return share.MkdirAll(s.fullPath(rel), 0o755)
	})
}

// smbGameFS exposes a directory/game relative to an SMB backend's base path.
type smbGameFS struct {
	svc       *smbService
	rootRel   string
	webPrefix string
	identity  string
}

func newSMBGameFS(svc *smbService, rootRel, webPrefix string) *smbGameFS {
	rootRel = strings.Trim(normalizeExtensionPath(rootRel), "/")
	webPrefix = normalizeObjectPrefix(webPrefix)
	return &smbGameFS{
		svc:       svc,
		rootRel:   rootRel,
		webPrefix: webPrefix,
		identity:  fmt.Sprintf("smb|%d|%s|%s|%s", svc.backendID, svc.cfg.identity(), rootRel, webPrefix),
	}
}

func (s *smbGameFS) Identity() string { return s.identity }

func (s *smbGameFS) rel(rel string) (string, bool) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return "", false
	}
	return joinGameRel(s.rootRel, clean), true
}

func (s *smbGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	full, ok := s.rel(rel)
	if !ok {
		return gameFileInfo{}, errGameFileNotFound
	}
	return s.svc.Stat(ctx, full)
}

func (s *smbGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	full, ok := s.rel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	return s.svc.ReadFile(ctx, full, limit)
}

func (s *smbGameFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	full, ok := s.rel(rel)
	if !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	return s.svc.readFileForServing(ctx, full, limit)
}

func (s *smbGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	full, ok := s.rel(rel)
	if !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	return s.svc.openRangeWithInfo(ctx, full, offset, length)
}

func (s *smbGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	full, ok := s.rel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	return s.svc.List(ctx, full)
}

type smbPackSource struct {
	svc *smbService
	rel string
}

func newSMBPackSource(svc *smbService, rel string) *smbPackSource {
	return &smbPackSource{svc: svc, rel: strings.Trim(normalizeExtensionPath(rel), "/")}
}

func (s *smbPackSource) Identity() string {
	return fmt.Sprintf("smbpack|%d|%s|%s", s.svc.backendID, s.svc.cfg.identity(), s.rel)
}
func (s *smbPackSource) CacheFiles() bool      { return true }
func (s *smbPackSource) ReadAheadBlocks() bool { return false }

func (s *smbPackSource) CacheVersion(ctx context.Context) (string, error) {
	return s.Identity(), nil
}

func (s *smbPackSource) ReadMeta(ctx context.Context) (packSourceMeta, error) {
	st, err := s.svc.statRaw(ctx, s.rel)
	if err != nil {
		return packSourceMeta{}, err
	}
	if st.IsDir() {
		return packSourceMeta{}, errGameFileNotFound
	}
	return packSourceMeta{Size: st.Size(), ModTime: st.ModTime(), ETag: smbFileETag(st)}, nil
}

func (s *smbPackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	return s.svc.OpenRange(ctx, s.rel, off, length)
}
