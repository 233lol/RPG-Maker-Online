package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscfg "github.com/aws/aws-sdk-go-v2/config"
	awscredentials "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/httpcache"
	"rpgmaker-online/internal/quickack"
)

const (
	s3FileCacheDefaultMB      = config.S3FileCacheDefaultMB
	s3FileCacheDefaultEntryMB = config.S3FileCacheDefaultEntryMB
	s3FileCacheDefaultTTLMin  = config.S3FileCacheDefaultTTLMin
	s3MetaCacheMaxEntries     = 8192
	s3MetaCacheTTL            = 5 * time.Minute
	s3MissingCacheMax         = 4096
	s3MissingCacheTTL         = 30 * time.Second
	s3DirCacheMaxEntries      = 2048
	s3DirCacheTTL             = 60 * time.Second
	s3UploadPartSize          = 8 << 20
	// 8 concurrent part uploads saturate a local Garage/NAS link (~78 MiB/s
	// measured vs ~45 MiB/s with 2); higher values gave no further gain.
	s3UploadConcurrency    = 8
	s3UploadDefaultWorkers = config.S3UploadDefaultWorkers
	s3UploadMaxWorkers     = config.S3UploadMaxWorkers
	s3HeadJSONReadLimit    = 4 << 20
	s3ManifestListMaxKeys  = 1000
	s3RangeBlockSize       = 1 << 20
	// Parallel range prefetch for large streamed files. 4 MiB chunks with 4
	// workers saturate the local S3 link (~73 MiB/s vs ~43 MiB/s single GET on
	// Garage); more workers gave no additional gain.
	s3ParallelRangeChunkSize = 4 << 20
	s3ParallelRangeWorkers   = 4
	s3ParallelRangeMinSpan   = 8 << 20
)

type s3CachedFile struct {
	data []byte
	info gameFileInfo
}

type s3Service struct {
	cfg    Config
	client *s3.Client
	//lint:ignore SA1019 aws-sdk-go-v2 still ships feature/s3/manager; migrate to transfermanager separately.
	uploader   *manager.Uploader
	files      *lruCache[string, s3CachedFile]
	dirs       *lruCache[string, []gameDirEntry]
	meta       *lruCache[string, s3ObjectMeta]
	missing    *lruCache[string, struct{}]
	metrics    *s3ServiceMetrics
	statFlight flightGroup[s3ObjectMeta]
	readFlight flightGroup[[]byte]
	listFlight flightGroup[[]gameDirEntry]
}

func newS3Service(cfg Config) (*s3Service, error) {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	metrics := &s3ServiceMetrics{}
	httpTransport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return quickack.Enable(conn), nil
		},
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		MaxConnsPerHost:       64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	httpClient := &http.Client{
		Transport: &s3MetricsTransport{base: httpTransport, metrics: metrics},
	}
	awsCfg, err := awscfg.LoadDefaultConfig(context.Background(),
		awscfg.WithRegion(cfg.S3Region),
		awscfg.WithCredentialsProvider(awscredentials.NewStaticCredentialsProvider(cfg.S3AccessKey, cfg.S3SecretKey, "")),
		awscfg.WithHTTPClient(httpClient),
	)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.S3Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.S3Endpoint)
		}
		o.UsePathStyle = cfg.S3PathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	//lint:ignore SA1019 aws-sdk-go-v2 still ships feature/s3/manager; migrate to transfermanager separately.
	uploader := manager.NewUploader(client, func(u *manager.Uploader) {
		u.PartSize = s3UploadPartSize
		u.Concurrency = s3UploadConcurrency
		u.LeavePartsOnError = false
		u.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	files := newLRUCache[string, s3CachedFile](8192, cfg.S3CacheBytes(), cfg.S3CacheTTL())
	files.Sliding = true
	meta := newLRUCache[string, s3ObjectMeta](s3MetaCacheMaxEntries, 0, s3MetaCacheTTL)
	meta.Sliding = true
	return &s3Service{
		cfg:      cfg,
		client:   client,
		uploader: uploader,
		files:    files,
		dirs:     newLRUCache[string, []gameDirEntry](s3DirCacheMaxEntries, 0, s3DirCacheTTL),
		meta:     meta,
		missing:  newLRUCache[string, struct{}](s3MissingCacheMax, 0, s3MissingCacheTTL),
		metrics:  metrics,
	}, nil
}

func (s *s3Service) clearCaches() {
	if s == nil {
		return
	}
	s.files.Clear()
	s.dirs.Clear()
	s.meta.Clear()
	s.missing.Clear()
}

// clearMissingCache only drops negative lookups, keeping hot file metadata and
// content caches intact for running games.
func (s *s3Service) clearMissingCache() {
	if s == nil {
		return
	}
	s.missing.Clear()
}

// invalidatePrefix drops cached entries for one game object prefix while
// leaving other games' caches untouched.
func (s *s3Service) invalidatePrefix(bucket, prefix string) {
	if s == nil {
		return
	}
	base := "s3|" + bucket + "|" + normalizeObjectPrefix(prefix) + "|"
	match := func(key string) bool { return strings.HasPrefix(key, base) }
	s.files.DeleteFunc(match)
	s.dirs.DeleteFunc(match)
	s.meta.DeleteFunc(match)
	s.missing.DeleteFunc(match)
}

// Check verifies connectivity and bucket/prefix permission with a tiny list.
func (s *s3Service) Check(ctx context.Context) error {
	input := &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.cfg.S3Bucket),
		MaxKeys: aws.Int32(1),
	}
	if p := normalizeObjectPrefix(s.cfg.S3Prefix); p != "" {
		input.Prefix = aws.String(p + "/")
	}
	_, err := s.client.ListObjectsV2(ctx, input)
	return err
}

func classifyS3Error(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchKey", "NotFound":
			return fmt.Errorf("%w: %v", errGameFileNotFound, err)
		}
	}
	var respErr interface{ HTTPStatusCode() int }
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == 404 {
		return fmt.Errorf("%w: %v", errGameFileNotFound, err)
	}
	return fmt.Errorf("%w: %v", errStorageUnavailable, err)
}

type s3ObjectMeta struct {
	Size    int64
	ETag    string
	ModTime time.Time
}

func normalizeETag(etag string) string {
	etag = strings.TrimSpace(etag)
	if etag == "" {
		return ""
	}
	if !strings.HasPrefix(etag, `"`) && !strings.HasPrefix(etag, `W/"`) {
		return `"` + etag + `"`
	}
	return etag
}

func (s *s3Service) HeadObject(ctx context.Context, bucket, key string) (s3ObjectMeta, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return s3ObjectMeta{}, classifyS3Error(err)
	}
	return s3ObjectMeta{
		Size:    aws.ToInt64(out.ContentLength),
		ETag:    normalizeETag(aws.ToString(out.ETag)),
		ModTime: aws.ToTime(out.LastModified),
	}, nil
}

// GetObject streams an object. offset >= 0 requests a byte range starting at
// offset with an optional length limit.
func (s *s3Service) GetObject(ctx context.Context, bucket, key string, offset, length int64) (io.ReadCloser, error) {
	body, _, err := s.GetObjectWithETag(ctx, bucket, key, offset, length)
	return body, err
}

// GetObjectWithETag streams an object/range and also returns its ETag so pack
// cache versions can follow in-place object replacements.
func (s *s3Service) GetObjectWithETag(ctx context.Context, bucket, key string, offset, length int64) (io.ReadCloser, string, error) {
	input := &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}
	if offset >= 0 {
		if length >= 0 {
			if length == 0 {
				return io.NopCloser(strings.NewReader("")), "", nil
			}
			input.Range = aws.String(fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
		} else {
			input.Range = aws.String(fmt.Sprintf("bytes=%d-", offset))
		}
	}
	out, err := s.client.GetObject(ctx, input)
	if err != nil {
		return nil, "", classifyS3Error(err)
	}
	return out.Body, aws.ToString(out.ETag), nil
}

func (s *s3Service) Upload(ctx context.Context, bucket, key string, body io.Reader, size int64) error {
	input := &s3.PutObjectInput{
		Bucket:      aws.String(bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String(contentTypeFor(key)),
	}
	if size >= 0 {
		input.ContentLength = aws.Int64(size)
	}
	//lint:ignore SA1019 aws-sdk-go-v2 still ships feature/s3/manager; migrate to transfermanager separately.
	if _, err := s.uploader.Upload(ctx, input); err != nil {
		return classifyS3Error(err)
	}
	return nil
}

// ListDelimited lists immediate children of prefix using "/" as the delimiter,
// returning files and simulated subdirectories.
func (s *s3Service) ListDelimited(ctx context.Context, bucket, prefix string) ([]gameDirEntry, error) {
	seen := map[string]bool{}
	var out []gameDirEntry
	var token *string
	for {
		input := &s3.ListObjectsV2Input{
			Bucket:    aws.String(bucket),
			Prefix:    aws.String(prefix),
			Delimiter: aws.String("/"),
		}
		if token != nil {
			input.ContinuationToken = token
		}
		res, err := s.client.ListObjectsV2(ctx, input)
		if err != nil {
			return nil, classifyS3Error(err)
		}
		for _, cp := range res.CommonPrefixes {
			p := strings.TrimSuffix(aws.ToString(cp.Prefix), "/")
			name := path.Base(p)
			if name == "" || name == "." || name == "/" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, gameDirEntry{Name: name, IsDir: true})
		}
		for _, obj := range res.Contents {
			key := aws.ToString(obj.Key)
			if key == "" || strings.HasSuffix(key, "/") || key == prefix {
				continue
			}
			rest := strings.TrimPrefix(key, prefix)
			if rest == "" || strings.Contains(rest, "/") || seen[rest] {
				continue
			}
			seen[rest] = true
			out = append(out, gameDirEntry{
				Name: rest, IsDir: false, Size: aws.ToInt64(obj.Size),
				ModTime: aws.ToTime(obj.LastModified), ETag: normalizeETag(aws.ToString(obj.ETag)),
			})
		}
		if !aws.ToBool(res.IsTruncated) || res.NextContinuationToken == nil {
			break
		}
		token = res.NextContinuationToken
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type s3ListedObject struct {
	Key  string
	Size int64
	ETag string
}

// ListAllObjects lists every object below prefix (no delimiter).
func (s *s3Service) ListAllObjects(ctx context.Context, bucket, prefix string) ([]s3ListedObject, error) {
	var out []s3ListedObject
	var token *string
	for {
		input := &s3.ListObjectsV2Input{
			Bucket:  aws.String(bucket),
			Prefix:  aws.String(prefix),
			MaxKeys: aws.Int32(s3ManifestListMaxKeys),
		}
		if token != nil {
			input.ContinuationToken = token
		}
		res, err := s.client.ListObjectsV2(ctx, input)
		if err != nil {
			return nil, classifyS3Error(err)
		}
		for _, obj := range res.Contents {
			key := aws.ToString(obj.Key)
			if key == "" {
				continue
			}
			out = append(out, s3ListedObject{Key: key, Size: aws.ToInt64(obj.Size), ETag: normalizeETag(aws.ToString(obj.ETag))})
		}
		if !aws.ToBool(res.IsTruncated) || res.NextContinuationToken == nil {
			break
		}
		token = res.NextContinuationToken
	}
	return out, nil
}

// DeleteObjects deletes the given keys in batches of 1000. Per-key errors
// returned by S3 (which still uses HTTP 200) are surfaced to the caller.
func (s *s3Service) DeleteObjects(ctx context.Context, bucket string, keys []string) error {
	var failed []string
	for len(keys) > 0 {
		n := len(keys)
		if n > 1000 {
			n = 1000
		}
		batch := keys[:n]
		keys = keys[n:]
		ids := make([]types.ObjectIdentifier, 0, len(batch))
		for _, k := range batch {
			ids = append(ids, types.ObjectIdentifier{Key: aws.String(k)})
		}
		out, err := s.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &types.Delete{Objects: ids, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return classifyS3Error(err)
		}
		for _, item := range out.Errors {
			key := aws.ToString(item.Key)
			code := aws.ToString(item.Code)
			msg := aws.ToString(item.Message)
			entry := key
			if code != "" {
				entry += " (" + code + ")"
			}
			if msg != "" {
				entry += ": " + msg
			}
			failed = append(failed, entry)
		}
	}
	if len(failed) > 0 {
		shown := failed
		if len(shown) > 5 {
			shown = append(append([]string{}, shown[:5]...), fmt.Sprintf("... and %d more", len(failed)-5))
		}
		return fmt.Errorf("S3 delete failed for %d object(s): %s", len(failed), strings.Join(shown, "; "))
	}
	return nil
}

// deleteObjectsBestEffort is used for cleanup after an operation has already
// failed; it keeps the error path bounded by its own timeout.
func (s *s3Service) deleteObjectsBestEffort(bucket string, keys []string) {
	if s == nil || len(keys) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = s.DeleteObjects(ctx, bucket, keys)
}

// s3GameFS maps slash-separated game-relative paths to object keys under the
// game's bucket prefix.
type s3GameFS struct {
	svc       *s3Service
	bucket    string
	prefix    string
	webPrefix string
	identity  string
}

func newS3GameFS(svc *s3Service, bucket, prefix, webPrefix string) *s3GameFS {
	prefix = normalizeObjectPrefix(prefix)
	webPrefix = normalizeObjectPrefix(webPrefix)
	return &s3GameFS{
		svc:       svc,
		bucket:    bucket,
		prefix:    prefix,
		webPrefix: webPrefix,
		identity:  "s3|" + bucket + "|" + prefix + "|" + webPrefix,
	}
}

func (s *s3GameFS) Identity() string { return s.identity }

// CachedFileLimit is the largest object size the S3 backend can cache.
func (s *s3GameFS) CachedFileLimit() int64 { return s.svc.cfg.S3CacheEntryLimit() }

func (s *s3GameFS) objectKey(rel string) string {
	if rel == "" {
		return s.prefix
	}
	if s.prefix == "" {
		return rel
	}
	return s.prefix + "/" + rel
}

func (s *s3GameFS) fileCacheKey(rel string) string {
	return s.identity + "|" + rel
}

func (s *s3GameFS) dirCacheKey(rel string) string {
	return s.identity + "|dir|" + rel
}

func (s *s3GameFS) missingCacheKey(rel string) string {
	return s.identity + "|missing|" + rel
}

// statMeta returns object metadata, using the metadata and negative caches and
// coalescing concurrent lookups for the same object.
func (s *s3GameFS) statMeta(ctx context.Context, clean string) (s3ObjectMeta, error) {
	cacheKey := s.fileCacheKey(clean)
	if meta, hit := s.svc.meta.Get(cacheKey); hit {
		return meta, nil
	}
	missingKey := s.missingCacheKey(clean)
	if _, hit := s.svc.missing.Get(missingKey); hit {
		return s3ObjectMeta{}, errGameFileNotFound
	}
	return s.svc.statFlight.Do(cacheKey, func() (s3ObjectMeta, error) {
		if meta, hit := s.svc.meta.Get(cacheKey); hit {
			return meta, nil
		}
		if _, hit := s.svc.missing.Get(missingKey); hit {
			return s3ObjectMeta{}, errGameFileNotFound
		}
		meta, err := s.svc.HeadObject(ctx, s.bucket, s.objectKey(clean))
		if err != nil {
			if errors.Is(err, errGameFileNotFound) {
				s.svc.missing.Put(missingKey, struct{}{}, 0)
			}
			return s3ObjectMeta{}, err
		}
		s.svc.meta.Put(cacheKey, meta, 0)
		return meta, nil
	})
}

// readMeta resolves metadata for a runtime read. Before issuing a per-object
// HEAD it seeds the metadata cache by listing the parent directory once, so a
// game load that touches many files in the same directory costs one LIST plus
// one GET per object instead of one HEAD plus one GET per object.
func (s *s3GameFS) readMeta(ctx context.Context, clean string) (s3ObjectMeta, error) {
	cacheKey := s.fileCacheKey(clean)
	if meta, hit := s.svc.meta.Get(cacheKey); hit {
		return meta, nil
	}
	missingKey := s.missingCacheKey(clean)
	if _, hit := s.svc.missing.Get(missingKey); hit {
		return s3ObjectMeta{}, errGameFileNotFound
	}
	parent := path.Dir(clean)
	if parent == "." {
		parent = ""
	}
	_, listErr := s.List(ctx, parent)
	if listErr == nil || errors.Is(listErr, errGameFileNotFound) {
		if meta, hit := s.svc.meta.Get(cacheKey); hit {
			return meta, nil
		}
		s.svc.missing.Put(missingKey, struct{}{}, 0)
		return s3ObjectMeta{}, errGameFileNotFound
	}
	return s.statMeta(ctx, clean)
}

func s3FileInfo(meta s3ObjectMeta) gameFileInfo {
	etag := meta.ETag
	if etag == "" {
		etag = httpcache.FileETag(meta.ModTime, meta.Size)
	}
	return gameFileInfo{Size: meta.Size, ModTime: meta.ModTime, ETag: etag}
}

func (s *s3GameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return gameFileInfo{}, errGameFileNotFound
	}
	if entry, hit := s.svc.files.Get(s.fileCacheKey(clean)); hit {
		return entry.info, nil
	}
	meta, err := s.statMeta(ctx, clean)
	if err != nil {
		return gameFileInfo{}, err
	}
	return s3FileInfo(meta), nil
}

type readSeekNopCloser struct {
	io.ReadSeeker
}

func (readSeekNopCloser) Close() error { return nil }

// OpenServing streams non-compressible S3 resources directly instead of
// buffering the whole object before the response starts. Small objects are
// still teed into the shared file cache once fully read; large objects fill
// the block cache through the range readers used by Open.
func (s *s3GameFS) OpenServing(ctx context.Context, rel string) (io.ReadSeekCloser, gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	if entry, hit := s.svc.files.Get(s.fileCacheKey(clean)); hit {
		return readSeekNopCloser{bytes.NewReader(entry.data)}, entry.info, nil
	}
	meta, err := s.readMeta(ctx, clean)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	info := s3FileInfo(meta)
	limit := s.svc.cfg.S3CacheEntryLimit()
	return &s3ServingReader{
		ctx: ctx, fs: s, clean: clean, meta: meta, info: info,
		cacheable: meta.Size > 0 && meta.Size <= limit,
	}, info, nil
}

type s3ServingReader struct {
	ctx       context.Context
	fs        *s3GameFS
	clean     string
	meta      s3ObjectMeta
	info      gameFileInfo
	pos       int64
	stream    io.ReadCloser
	cacheable bool
	cacheBuf  []byte
	finished  bool
	closed    bool
}

func (r *s3ServingReader) closeStream() {
	if r.stream != nil {
		_ = r.stream.Close()
		r.stream = nil
	}
}

func (r *s3ServingReader) commitCache() {
	if r.finished {
		return
	}
	r.finished = true
	r.closeStream()
	if r.cacheable && r.cacheBuf != nil && int64(len(r.cacheBuf)) == r.meta.Size &&
		r.meta.Size <= r.fs.svc.cfg.S3CacheEntryLimit() {
		data := r.cacheBuf
		r.fs.svc.files.Put(r.fs.fileCacheKey(r.clean), s3CachedFile{data: data, info: r.info}, int64(len(data)))
	}
	r.cacheBuf = nil
	r.cacheable = false
}

func (r *s3ServingReader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.ErrClosedPipe
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.meta.Size {
		r.commitCache()
		return 0, io.EOF
	}
	if r.stream == nil {
		if r.cacheable && (r.pos != 0 || r.cacheBuf != nil) {
			r.cacheable = false
			r.cacheBuf = nil
		}
		rc, _, err := r.fs.Open(r.ctx, r.clean, r.pos, -1)
		if err != nil {
			return 0, err
		}
		r.stream = rc
	}
	n, err := r.stream.Read(p)
	if n > 0 {
		r.pos += int64(n)
		if r.cacheable {
			if r.cacheBuf == nil {
				r.cacheBuf = make([]byte, 0, r.meta.Size)
			}
			r.cacheBuf = append(r.cacheBuf, p[:n]...)
		}
		if r.pos >= r.meta.Size {
			r.commitCache()
		}
	}
	if err != nil {
		if errors.Is(err, io.EOF) && r.pos >= r.meta.Size {
			r.commitCache()
		} else {
			r.closeStream()
			if !errors.Is(err, io.EOF) {
				r.cacheBuf = nil
				r.cacheable = false
			}
		}
	}
	return n, err
}

func (r *s3ServingReader) Seek(offset int64, whence int) (int64, error) {
	if r.closed {
		return 0, errors.New("s3 serving reader closed")
	}
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.meta.Size + offset
	default:
		return 0, errors.New("s3 serving reader: invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("s3 serving reader: negative position")
	}
	if abs != r.pos {
		r.closeStream()
		if r.cacheBuf != nil {
			r.cacheBuf = nil
			r.cacheable = false
		}
	}
	r.pos = abs
	return abs, nil
}

func (r *s3ServingReader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.closeStream()
	r.cacheBuf = nil
	return nil
}

func (s *s3GameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	meta, err := s.readMeta(ctx, clean)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	info := s3FileInfo(meta)
	key := s.objectKey(clean)
	start := offset
	if start < 0 {
		start = 0
	}
	span := length
	if span < 0 || start+span > meta.Size {
		span = meta.Size - start
	}
	if span <= 0 {
		return io.NopCloser(strings.NewReader("")), info, nil
	}
	if meta.Size > s.svc.cfg.S3CacheEntryLimit() {
		if rc, ok := s.openCachedRangeBlocks(ctx, clean, key, meta, start, span); ok {
			return rc, info, nil
		}
		if span >= s3RangeBlockSize || s.hasCachedRangeBlock(key, meta, start, span) {
			return newS3ParallelRangeReader(ctx, s.svc, s.bucket, key, meta, start, span), info, nil
		}
	}
	body, err := s.svc.GetObject(ctx, s.bucket, key, offset, length)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	return body, info, nil
}

func s3BlockCacheKey(bucket, key string, meta s3ObjectMeta, blockStart int64) string {
	return "s3|" + bucket + "|" + key + "|blk|" + meta.ETag + "|" + fmt.Sprintf("%d-%d", blockStart, meta.Size)
}

func s3BlockLength(total, blockStart int64) int64 {
	length := int64(s3RangeBlockSize)
	if blockStart+length > total {
		length = total - blockStart
	}
	return length
}

// openCachedRangeBlocks serves a range from already-cached 1 MiB blocks when
// every block covering the range is resident. It never issues new S3 requests.
func (s *s3GameFS) openCachedRangeBlocks(ctx context.Context, clean, key string, meta s3ObjectMeta, start, span int64) (io.ReadCloser, bool) {
	end := start + span
	first := start / s3RangeBlockSize
	last := (end - 1) / s3RangeBlockSize
	for idx := first; idx <= last; idx++ {
		blockStart := idx * s3RangeBlockSize
		entry, hit := s.svc.files.Get(s3BlockCacheKey(s.bucket, key, meta, blockStart))
		if !hit || int64(len(entry.data)) != s3BlockLength(meta.Size, blockStart) {
			return nil, false
		}
	}
	fetch := func(fctx context.Context, blockStart, blockLen int64) ([]byte, error) {
		cacheKey := s3BlockCacheKey(s.bucket, key, meta, blockStart)
		if entry, hit := s.svc.files.Get(cacheKey); hit && int64(len(entry.data)) == blockLen {
			return entry.data, nil
		}
		data, err := s.svc.readRangeBytes(fctx, s.bucket, key, blockStart, blockLen)
		if err != nil {
			return nil, err
		}
		s.svc.files.Put(cacheKey, s3CachedFile{data: data}, int64(len(data)))
		return data, nil
	}
	return &s3BlockReader{ctx: ctx, fetch: fetch, total: meta.Size, pos: start, end: end, curIdx: -1}, true
}

func (s *s3GameFS) hasCachedRangeBlock(key string, meta s3ObjectMeta, start, span int64) bool {
	if span <= 0 {
		return false
	}
	end := start + span
	first := start / s3RangeBlockSize
	last := (end - 1) / s3RangeBlockSize
	for idx := first; idx <= last; idx++ {
		blockStart := idx * s3RangeBlockSize
		blockLen := s3BlockLength(meta.Size, blockStart)
		if entry, hit := s.svc.files.Get(s3BlockCacheKey(s.bucket, key, meta, blockStart)); hit && int64(len(entry.data)) == blockLen {
			return true
		}
	}
	return false
}

func (s *s3Service) readRangeBytes(ctx context.Context, bucket, key string, off, length int64) ([]byte, error) {
	body, err := s.GetObject(ctx, bucket, key, off, length)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(body, length+1))
	_ = body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, readErr)
	}
	if int64(len(data)) != length {
		return nil, fmt.Errorf("%w: object changed while reading", errStorageUnavailable)
	}
	return data, nil
}

// cacheRangeBlocks stores the aligned 1 MiB blocks fully contained in a
// prefetched range so later opens/seeks can be served from the shared cache.
func (s *s3Service) cacheRangeBlocks(bucket, key string, meta s3ObjectMeta, off int64, data []byte) {
	if s == nil || s.files == nil || len(data) == 0 || meta.Size <= 0 {
		return
	}
	end := off + int64(len(data))
	firstIdx := (off + s3RangeBlockSize - 1) / s3RangeBlockSize
	for blockStart := firstIdx * s3RangeBlockSize; blockStart < end; blockStart += s3RangeBlockSize {
		blockLen := s3BlockLength(meta.Size, blockStart)
		if blockLen <= 0 || blockStart < off || blockStart+blockLen > end {
			continue
		}
		start := int(blockStart - off)
		block := make([]byte, blockLen)
		copy(block, data[start:start+int(blockLen)])
		s.files.Put(s3BlockCacheKey(bucket, key, meta, blockStart), s3CachedFile{data: block}, blockLen)
	}
}

// readRangeWithCache returns raw bytes [start,end) for an object, serving
// already cached 1 MiB blocks locally and fetching only missing byte spans.
// Complete blocks contained in fetched spans are cached for later seeks.
func (s *s3Service) readRangeWithCache(ctx context.Context, bucket, key string, meta s3ObjectMeta, start, end int64) ([]byte, error) {
	if start < 0 {
		start = 0
	}
	if end > meta.Size {
		end = meta.Size
	}
	if start >= end {
		return []byte{}, nil
	}
	out := make([]byte, end-start)
	pos := start
	for pos < end {
		idx := pos / s3RangeBlockSize
		blockStart := idx * s3RangeBlockSize
		blockLen := s3BlockLength(meta.Size, blockStart)
		blockEnd := blockStart + blockLen
		if entry, hit := s.files.Get(s3BlockCacheKey(bucket, key, meta, blockStart)); hit && int64(len(entry.data)) == blockLen {
			segEnd := end
			if segEnd > blockEnd {
				segEnd = blockEnd
			}
			copy(out[pos-start:segEnd-start], entry.data[pos-blockStart:segEnd-blockStart])
			pos = segEnd
			continue
		}
		fetchStart := pos
		fetchEnd := pos
		for fetchEnd < end {
			bIdx := fetchEnd / s3RangeBlockSize
			bStart := bIdx * s3RangeBlockSize
			bLen := s3BlockLength(meta.Size, bStart)
			bEnd := bStart + bLen
			if fetchEnd != fetchStart && fetchEnd == bStart {
				if entry, hit := s.files.Get(s3BlockCacheKey(bucket, key, meta, bStart)); hit && int64(len(entry.data)) == bLen {
					break
				}
			}
			if bEnd > end {
				fetchEnd = end
				break
			}
			fetchEnd = bEnd
		}
		data, err := s.readRangeBytes(ctx, bucket, key, fetchStart, fetchEnd-fetchStart)
		if err != nil {
			return nil, err
		}
		copy(out[fetchStart-start:fetchEnd-start], data)
		s.cacheRangeBlocks(bucket, key, meta, fetchStart, data)
		pos = fetchEnd
	}
	return out, nil
}

type s3ParallelChunk struct {
	start int64
	data  []byte
}

type s3ParallelJob struct {
	start int64
	end   int64
}

// s3ParallelRangeReader streams a contiguous byte range using multiple
// concurrent Range GETs in order. Chunks are aligned to 4 MiB boundaries so
// every fetched chunk fills complete cache blocks and later overlapping reads
// reuse them. It bounds both in-flight requests and out-of-order buffered
// chunks to workers, so memory stays around workers*chunkSize (16 MiB).
type s3ParallelRangeReader struct {
	ctx       context.Context
	cancel    context.CancelFunc
	end       int64
	nextRead  int64
	results   chan s3ParallelChunk
	errCh     chan error
	pending   map[int64][]byte
	cur       []byte
	curOff    int
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func newS3ParallelRangeReader(ctx context.Context, svc *s3Service, bucket, key string, meta s3ObjectMeta, start, span int64) io.ReadCloser {
	rctx, cancel := context.WithCancel(ctx)
	r := &s3ParallelRangeReader{
		ctx: rctx, cancel: cancel,
		end:      start + span,
		nextRead: start,
		results:  make(chan s3ParallelChunk, s3ParallelRangeWorkers),
		errCh:    make(chan error, 1),
		pending:  make(map[int64][]byte),
	}
	jobs := make(chan s3ParallelJob)
	for i := 0; i < s3ParallelRangeWorkers; i++ {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			for job := range jobs {
				data, err := svc.readRangeWithCache(rctx, bucket, key, meta, job.start, job.end)
				if err != nil {
					select {
					case r.errCh <- err:
					default:
					}
					cancel()
					return
				}
				select {
				case r.results <- s3ParallelChunk{start: job.start, data: data}:
				case <-rctx.Done():
					return
				}
			}
		}()
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer close(jobs)
		for off := start; off < r.end; {
			next := (off/s3ParallelRangeChunkSize + 1) * s3ParallelRangeChunkSize
			if next <= off || next > r.end {
				next = r.end
			}
			select {
			case jobs <- s3ParallelJob{start: off, end: next}:
			case <-rctx.Done():
				return
			}
			off = next
		}
	}()
	return r
}

func (r *s3ParallelRangeReader) loadNextChunk() error {
	for {
		if data, ok := r.pending[r.nextRead]; ok {
			delete(r.pending, r.nextRead)
			r.cur = data
			r.nextRead += int64(len(data))
			return nil
		}
		select {
		case chunk := <-r.results:
			if chunk.start == r.nextRead {
				r.cur = chunk.data
				r.nextRead += int64(len(chunk.data))
				return nil
			}
			r.pending[chunk.start] = chunk.data
		case err := <-r.errCh:
			return err
		case <-r.ctx.Done():
			select {
			case err := <-r.errCh:
				return err
			default:
			}
			return r.ctx.Err()
		}
	}
}

func (r *s3ParallelRangeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.curOff >= len(r.cur) {
		r.cur = nil
		r.curOff = 0
		if r.nextRead >= r.end {
			return 0, io.EOF
		}
		if err := r.loadNextChunk(); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.cur[r.curOff:])
	r.curOff += n
	return n, nil
}

func (r *s3ParallelRangeReader) Close() error {
	r.closeOnce.Do(func() {
		r.cancel()
		r.wg.Wait()
	})
	return nil
}

type s3BlockReader struct {
	ctx    context.Context
	fetch  func(context.Context, int64, int64) ([]byte, error)
	total  int64
	pos    int64
	end    int64
	cur    []byte
	curIdx int64
}

func (r *s3BlockReader) Read(p []byte) (int, error) {
	if r.pos >= r.end {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	idx := r.pos / s3RangeBlockSize
	if r.cur == nil || r.curIdx != idx {
		blockStart := idx * s3RangeBlockSize
		blockLen := s3BlockLength(r.total, blockStart)
		data, err := r.fetch(r.ctx, blockStart, blockLen)
		if err != nil {
			return 0, err
		}
		r.cur, r.curIdx = data, idx
	}
	off := r.pos - idx*s3RangeBlockSize
	if off >= int64(len(r.cur)) {
		return 0, fmt.Errorf("%w: short range block", errStorageUnavailable)
	}
	n := copy(p, r.cur[off:])
	if max := r.end - r.pos; int64(n) > max {
		n = int(max)
	}
	r.pos += int64(n)
	return n, nil
}

func (r *s3BlockReader) Close() error { return nil }

func (s *s3GameFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	if entry, hit := s.svc.files.Get(s.fileCacheKey(clean)); hit {
		if limit <= 0 || entry.info.Size > limit {
			return nil, entry.info, nil
		}
		return entry.data, entry.info, nil
	}
	meta, err := s.readMeta(ctx, clean)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	info := s3FileInfo(meta)
	if limit <= 0 || meta.Size > limit {
		return nil, info, nil
	}
	data, err := s.ReadFile(ctx, clean, limit)
	if err != nil {
		return nil, info, err
	}
	return data, info, nil
}

func (s *s3GameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	cacheKey := s.fileCacheKey(clean)
	if entry, hit := s.svc.files.Get(cacheKey); hit {
		data := entry.data
		if int64(len(data)) > limit {
			data = data[:limit]
		}
		return data, nil
	}
	meta, err := s.readMeta(ctx, clean)
	if err != nil {
		return nil, err
	}
	info := s3FileInfo(meta)
	key := s.objectKey(clean)
	if meta.Size <= limit && meta.Size <= s.svc.cfg.S3CacheEntryLimit() {
		data, err := s.svc.readFlight.Do(cacheKey, func() ([]byte, error) {
			if entry, hit := s.svc.files.Get(cacheKey); hit {
				return entry.data, nil
			}
			body, err := s.svc.GetObject(ctx, s.bucket, key, -1, -1)
			if err != nil {
				return nil, err
			}
			data, readErr := io.ReadAll(io.LimitReader(body, meta.Size+1))
			body.Close()
			if readErr != nil {
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, readErr)
			}
			if int64(len(data)) != meta.Size {
				// Object changed between HEAD and GET; don't cache it.
				return data, nil
			}
			s.svc.meta.Put(cacheKey, meta, 0)
			s.svc.files.Put(cacheKey, s3CachedFile{data: data, info: info}, int64(len(data)))
			return data, nil
		})
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			data = data[:limit]
		}
		return data, nil
	}
	readLen := limit
	if meta.Size < readLen {
		readLen = meta.Size
	}
	if readLen <= 0 {
		return []byte{}, nil
	}
	if readLen >= s3ParallelRangeMinSpan {
		rc := newS3ParallelRangeReader(ctx, s.svc, s.bucket, key, meta, 0, readLen)
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, readLen))
		if err != nil {
			if errors.Is(err, errStorageUnavailable) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		return data, nil
	}
	body, err := s.svc.GetObject(ctx, s.bucket, key, 0, readLen)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, readLen))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	return data, nil
}

func (s *s3GameFS) cacheListedMeta(clean string, entries []gameDirEntry) {
	for _, e := range entries {
		if e.IsDir {
			continue
		}
		if e.ETag == "" && e.ModTime.IsZero() {
			continue
		}
		rel := joinGameRel(clean, e.Name)
		if rel == "" {
			continue
		}
		s.svc.meta.Put(s.fileCacheKey(rel), s3ObjectMeta{Size: e.Size, ETag: e.ETag, ModTime: e.ModTime}, 0)
	}
}

func (s *s3GameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	cacheKey := s.dirCacheKey(clean)
	if cached, hit := s.svc.dirs.Get(cacheKey); hit {
		if len(cached) == 0 {
			return nil, errGameFileNotFound
		}
		s.cacheListedMeta(clean, cached)
		out := make([]gameDirEntry, len(cached))
		copy(out, cached)
		return out, nil
	}
	prefix := s.objectKey(clean)
	if prefix != "" {
		prefix += "/"
	}
	entries, err := s.svc.listFlight.Do(cacheKey, func() ([]gameDirEntry, error) {
		if cached, hit := s.svc.dirs.Get(cacheKey); hit {
			return cached, nil
		}
		entries, err := s.svc.ListDelimited(ctx, s.bucket, prefix)
		if err != nil {
			return nil, err
		}
		if len(entries) == 0 {
			s.svc.dirs.Put(cacheKey, nil, 0)
			return nil, nil
		}
		s.svc.dirs.Put(cacheKey, entries, int64(len(entries)*64))
		return entries, nil
	})
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errGameFileNotFound
	}
	s.cacheListedMeta(clean, entries)
	out := make([]gameDirEntry, len(entries))
	copy(out, entries)
	return out, nil
}

// s3PrefixListing groups immediate child prefixes and single-file archive
// objects under an S3 prefix.
type s3PrefixListing struct {
	Prefixes []string
	Packs    []string
	Tars     []string
	Zips     []string
	Sevens   []string
}

// listChildPrefixesAndArchives lists immediate child directory prefixes,
// .rmopk pack objects and directly-run .tar/.zip/.7z objects under prefix.
func (s *s3Service) listChildPrefixesAndArchives(ctx context.Context, bucket, prefix string) (s3PrefixListing, error) {
	var out s3PrefixListing
	var token *string
	for {
		input := &s3.ListObjectsV2Input{
			Bucket:    aws.String(bucket),
			Prefix:    aws.String(prefix),
			Delimiter: aws.String("/"),
		}
		if token != nil {
			input.ContinuationToken = token
		}
		res, err := s.client.ListObjectsV2(ctx, input)
		if err != nil {
			return out, classifyS3Error(err)
		}
		for _, cp := range res.CommonPrefixes {
			p := strings.TrimSuffix(aws.ToString(cp.Prefix), "/")
			if p != "" {
				out.Prefixes = append(out.Prefixes, p)
			}
		}
		for _, obj := range res.Contents {
			key := aws.ToString(obj.Key)
			if key == "" || strings.HasSuffix(key, "/") {
				continue
			}
			switch directArchiveKindForPath(key) {
			case storageKindPack():
				out.Packs = append(out.Packs, key)
			case storageKindTar():
				out.Tars = append(out.Tars, key)
			case storageKindZip():
				out.Zips = append(out.Zips, key)
			case storageKind7z():
				out.Sevens = append(out.Sevens, key)
			}
		}
		if !aws.ToBool(res.IsTruncated) || res.NextContinuationToken == nil {
			break
		}
		token = res.NextContinuationToken
	}
	sort.Strings(out.Prefixes)
	sort.Strings(out.Packs)
	sort.Strings(out.Tars)
	sort.Strings(out.Zips)
	sort.Strings(out.Sevens)
	return out, nil
}
