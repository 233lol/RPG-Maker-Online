package app

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeS3Object struct {
	data []byte
	etag string
	mod  time.Time
}

type fakeS3Upload struct {
	key   string
	parts map[int][]byte
}

type fakeS3 struct {
	mu           sync.Mutex
	bucket       string
	objects      map[string]fakeS3Object
	uploads      map[string]*fakeS3Upload
	nextUpload   int
	failPutKeys  map[string]int
	deleteErrors map[string]string
	failAll      bool
	requests     int
	keyRequests  map[string]int
	keyMethods   map[string]map[string]int
	multiparts   int
}

func newFakeS3(t *testing.T, bucket string) (*fakeS3, *httptest.Server) {
	t.Helper()
	f := &fakeS3{
		bucket:       bucket,
		objects:      map[string]fakeS3Object{},
		uploads:      map[string]*fakeS3Upload{},
		failPutKeys:  map[string]int{},
		deleteErrors: map[string]string{},
		keyRequests:  map[string]int{},
		keyMethods:   map[string]map[string]int{},
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func md5HexString(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (f *fakeS3) put(key string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]byte(nil), data...)
	f.objects[key] = fakeS3Object{data: cp, etag: `"` + md5HexString(cp) + `"`, mod: time.Now().UTC().Truncate(time.Second)}
}

func (f *fakeS3) get(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj, ok := f.objects[key]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), obj.data...), true
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (f *fakeS3) setFailPut(key string, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failPutKeys[key] = count
}

func (f *fakeS3) setFailAll(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAll = v
}

func (f *fakeS3) multipartCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.multiparts
}

func (f *fakeS3) keyRequestCount(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keyRequests[key]
}

func (f *fakeS3) keyMethodCount(key, method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keyMethods[key][method]
}

func fakeS3Error(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`,
		xmlEscape(code), xmlEscape(msg))
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	f.mu.Unlock()

	f.mu.Lock()
	failAll := f.failAll
	f.mu.Unlock()
	if failAll {
		fakeS3Error(w, 500, "InternalError", "injected failure")
		return
	}

	p := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key := "", ""
	if p == f.bucket {
		bucket = f.bucket
	} else if strings.HasPrefix(p, f.bucket+"/") {
		bucket = f.bucket
		key = strings.TrimPrefix(p, f.bucket+"/")
	} else {
		// Treat the first path segment as the bucket name for path-style calls.
		if i := strings.IndexByte(p, '/'); i >= 0 {
			bucket, key = p[:i], p[i+1:]
		} else {
			bucket = p
		}
	}
	if bucket != f.bucket {
		fakeS3Error(w, 404, "NoSuchBucket", "bucket not found")
		return
	}
	if key != "" {
		f.mu.Lock()
		f.keyRequests[key]++
		if f.keyMethods[key] == nil {
			f.keyMethods[key] = map[string]int{}
		}
		f.keyMethods[key][r.Method]++
		f.mu.Unlock()
	}
	q := r.URL.Query()

	if key == "" {
		switch {
		case r.Method == http.MethodGet && (q.Has("list-type") || q.Has("prefix") || q.Has("delimiter")):
			f.listObjects(w, r, q.Get("prefix"), q.Get("delimiter"))
		case r.Method == http.MethodPost && q.Has("delete"):
			f.deleteObjects(w, r)
		default:
			fakeS3Error(w, 404, "NoSuchKey", "not found")
		}
		return
	}

	switch r.Method {
	case http.MethodPut:
		if q.Has("uploadId") && q.Has("partNumber") {
			f.uploadPart(w, r, key, q.Get("uploadId"), q.Get("partNumber"))
		} else {
			f.putObject(w, r, key)
		}
	case http.MethodGet:
		f.getObject(w, r, key, false)
	case http.MethodHead:
		f.getObject(w, r, key, true)
	case http.MethodDelete:
		if q.Has("uploadId") {
			f.mu.Lock()
			delete(f.uploads, q.Get("uploadId"))
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		if q.Has("uploads") {
			f.createMultipart(w, key)
		} else if q.Has("uploadId") {
			f.completeMultipart(w, r, key, q.Get("uploadId"))
		} else {
			fakeS3Error(w, 400, "InvalidRequest", "unsupported post")
		}
	default:
		fakeS3Error(w, 405, "MethodNotAllowed", "method not allowed")
	}
}

func (f *fakeS3) putObject(w http.ResponseWriter, r *http.Request, key string) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		fakeS3Error(w, 400, "InvalidRequest", err.Error())
		return
	}
	f.mu.Lock()
	if n := f.failPutKeys[key]; n > 0 {
		f.failPutKeys[key] = n - 1
		f.mu.Unlock()
		fakeS3Error(w, 500, "InternalError", "injected put failure")
		return
	}
	f.objects[key] = fakeS3Object{data: data, etag: `"` + md5HexString(data) + `"`, mod: time.Now().UTC().Truncate(time.Second)}
	f.mu.Unlock()
	w.Header().Set("ETag", `"`+md5HexString(data)+`"`)
	w.WriteHeader(http.StatusOK)
}

func (f *fakeS3) getObject(w http.ResponseWriter, r *http.Request, key string, headOnly bool) {
	f.mu.Lock()
	obj, ok := f.objects[key]
	f.mu.Unlock()
	if !ok {
		if headOnly {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fakeS3Error(w, 404, "NoSuchKey", "key not found")
		return
	}
	size := int64(len(obj.data))
	w.Header().Set("ETag", obj.etag)
	w.Header().Set("Last-Modified", obj.mod.UTC().Format(http.TimeFormat))
	w.Header().Set("Accept-Ranges", "bytes")
	if headOnly {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj.data)
		return
	}
	spec := strings.TrimPrefix(rangeHeader, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		fakeS3Error(w, 416, "InvalidRange", "bad range")
		return
	}
	start, err1 := strconv.ParseInt(parts[0], 10, 64)
	end := size - 1
	var err2 error
	if parts[1] != "" {
		end, err2 = strconv.ParseInt(parts[1], 10, 64)
	}
	if err1 != nil || err2 != nil || start < 0 || start >= size || end < start {
		fakeS3Error(w, 416, "InvalidRange", "bad range")
		return
	}
	if end >= size {
		end = size - 1
	}
	slice := obj.data[start : end+1]
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(slice)
}

func (f *fakeS3) listObjects(w http.ResponseWriter, r *http.Request, prefix, delimiter string) {
	f.mu.Lock()
	keys := make([]string, 0, len(f.objects))
	for k := range f.objects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	type contentItem struct {
		key  string
		size int64
		etag string
		mod  time.Time
	}
	var contents []contentItem
	commonSet := map[string]bool{}
	for _, key := range keys {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		rest := strings.TrimPrefix(key, prefix)
		if delimiter != "" {
			if idx := strings.Index(rest, delimiter); idx >= 0 {
				commonSet[prefix+rest[:idx+len(delimiter)]] = true
				continue
			}
		}
		obj := f.objects[key]
		contents = append(contents, contentItem{key: key, size: int64(len(obj.data)), etag: obj.etag, mod: obj.mod})
	}
	f.mu.Unlock()
	commons := make([]string, 0, len(commonSet))
	for cp := range commonSet {
		commons = append(commons, cp)
	}
	sort.Strings(commons)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&b, `<Name>%s</Name>`, xmlEscape(f.bucket))
	fmt.Fprintf(&b, `<Prefix>%s</Prefix>`, xmlEscape(prefix))
	fmt.Fprintf(&b, `<KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`, len(contents)+len(commons))
	for _, c := range contents {
		fmt.Fprintf(&b, `<Contents><Key>%s</Key><LastModified>%s</LastModified><ETag>%s</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`,
			xmlEscape(c.key), c.mod.UTC().Format(time.RFC3339), xmlEscape(c.etag), c.size)
	}
	for _, cp := range commons {
		fmt.Fprintf(&b, `<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>`, xmlEscape(cp))
	}
	b.WriteString(`</ListBucketResult>`)
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func (f *fakeS3) deleteObjects(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	_ = xml.Unmarshal(body, &req)
	var errXML strings.Builder
	f.mu.Lock()
	for _, obj := range req.Objects {
		if code, fail := f.deleteErrors[obj.Key]; fail {
			fmt.Fprintf(&errXML, `<Error><Key>%s</Key><Code>%s</Code><Message>injected delete failure</Message></Error>`, xmlEscape(obj.Key), xmlEscape(code))
			continue
		}
		delete(f.objects, obj.Key)
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</DeleteResult>`, errXML.String())
}

func (f *fakeS3) createMultipart(w http.ResponseWriter, key string) {
	f.mu.Lock()
	f.nextUpload++
	f.multiparts++
	id := fmt.Sprintf("upload-%d", f.nextUpload)
	f.uploads[id] = &fakeS3Upload{key: key, parts: map[int][]byte{}}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>`,
		xmlEscape(f.bucket), xmlEscape(key), xmlEscape(id))
}

func (f *fakeS3) uploadPart(w http.ResponseWriter, r *http.Request, key, uploadID, partNumber string) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		fakeS3Error(w, 400, "InvalidRequest", err.Error())
		return
	}
	n, err := strconv.Atoi(partNumber)
	if err != nil || n < 1 {
		fakeS3Error(w, 400, "InvalidArgument", "bad part number")
		return
	}
	f.mu.Lock()
	up := f.uploads[uploadID]
	if up == nil || up.key != key {
		f.mu.Unlock()
		fakeS3Error(w, 404, "NoSuchUpload", "upload not found")
		return
	}
	up.parts[n] = data
	f.mu.Unlock()
	etag := `"` + md5HexString(data) + `"`
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

func (f *fakeS3) completeMultipart(w http.ResponseWriter, r *http.Request, key, uploadID string) {
	_, _ = io.ReadAll(r.Body)
	f.mu.Lock()
	up := f.uploads[uploadID]
	if up == nil || up.key != key {
		f.mu.Unlock()
		fakeS3Error(w, 404, "NoSuchUpload", "upload not found")
		return
	}
	nums := make([]int, 0, len(up.parts))
	for n := range up.parts {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var buf bytes.Buffer
	for _, n := range nums {
		buf.Write(up.parts[n])
	}
	data := buf.Bytes()
	etag := `"` + md5HexString(data) + `"`
	f.objects[key] = fakeS3Object{data: data, etag: etag, mod: time.Now().UTC().Truncate(time.Second)}
	delete(f.uploads, uploadID)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Location>http://example/%s/%s</Location><Bucket>%s</Bucket><Key>%s</Key><ETag>%s</ETag></CompleteMultipartUploadResult>`,
		xmlEscape(f.bucket), xmlEscape(key), xmlEscape(f.bucket), xmlEscape(key), xmlEscape(etag))
}
