package nodeproto

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Method names shared by the HTTP and WebSocket transports.
const (
	MethodInfo         = "info"
	MethodList         = "fs.list"
	MethodStat         = "fs.stat"
	MethodRead         = "fs.read"
	MethodOpen         = "fs.open"
	MethodPackStart    = "pack.start"
	MethodPackStatus   = "pack.status"
	MethodPackCancel   = "pack.cancel"
	MethodPackDelete   = "pack.delete"
	MethodPackStream   = "pack.stream"
	MethodPackDownload = "pack.download"
	MethodWrite        = "fs.write"
	MethodDelete       = "fs.delete"
	MethodMove         = "fs.move"
)

// RPC error codes. Main maps these onto storage errors.
const (
	CodeNotFound    = "not_found"
	CodeUnavailable = "unavailable"
	CodeInvalid     = "invalid"
	CodeForbidden   = "forbidden"
	CodeConflict    = "conflict"
	CodeInternal    = "internal"
)

// RPCError is a transport-neutral error returned by a storage node.
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// Errorf builds a coded protocol error.
func Errorf(code, format string, args ...any) *RPCError {
	return &RPCError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// CodeOf extracts the protocol error code from err.
func CodeOf(err error) string {
	var re *RPCError
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

type RootInfo struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type Info struct {
	NodeID        string     `json:"node_id"`
	Version       string     `json:"version"`
	Roots         []RootInfo `json:"roots"`
	CacheFiles    int        `json:"cache_files,omitempty"`
	CacheBytes    int64      `json:"cache_bytes,omitempty"`
	CacheMaxBytes int64      `json:"cache_max_bytes,omitempty"`
}

type Entry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size,omitempty"`
	ModTime int64  `json:"mod_time,omitempty"`
	ETag    string `json:"etag,omitempty"`
}

type FileMeta struct {
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
	ETag    string `json:"etag,omitempty"`
}

type ListParams struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

type ListResult struct {
	Entries []Entry `json:"entries"`
}

type StatParams struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

type ReadParams struct {
	Root  string `json:"root"`
	Path  string `json:"path"`
	Limit int64  `json:"limit,omitempty"`
}

type ReadResult struct {
	Data []byte `json:"data"`
}

type WriteParams struct {
	Root     string `json:"root"`
	Path     string `json:"path"`
	Offset   int64  `json:"offset,omitempty"`
	Truncate bool   `json:"truncate,omitempty"`
	Data     []byte `json:"data"`
}

type DeleteParams struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

type MoveParams struct {
	Root string `json:"root"`
	From string `json:"from"`
	To   string `json:"to"`
}

type OpenParams struct {
	Root   string `json:"root"`
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
}

// PackRequest asks a storage node to convert a game directory into .rmopk.
// Mode is "stream" (forward-only bytes are sent while conversion runs) or
// "cached" (the node finishes and verifies the pack in its local cache first).
type PackRequest struct {
	Root            string `json:"root"`
	Path            string `json:"path"`
	Compress        string `json:"compress"`
	ChunkKB         int    `json:"chunk_kb,omitempty"`
	Level           int    `json:"level,omitempty"`
	DictLevel       int    `json:"dict_level,omitempty"`
	MaxCompressMB   int    `json:"max_compress_mb,omitempty"`
	NoSync          bool   `json:"no_sync,omitempty"`
	Mode            string `json:"mode"`
	PrefetchWorkers int    `json:"prefetch_workers,omitempty"`
	PrefetchMaxKB   int    `json:"prefetch_max_kb,omitempty"`
}

type PackStatusParams struct {
	ID string `json:"id"`
}

type PackDownloadParams struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
}

// PackJob is the status view of a node-side pack conversion.
type PackJob struct {
	ID             string `json:"id"`
	State          string `json:"state"` // running | done | failed | canceled
	Mode           string `json:"mode"`
	Error          string `json:"error,omitempty"`
	Files          int    `json:"files"`
	ProcessedFiles int    `json:"processed_files"`
	ProcessedBytes int64  `json:"processed_bytes"`
	TotalBytes     int64  `json:"total_bytes"`
	StoredBytes    int64  `json:"stored_bytes"`
	Size           int64  `json:"size,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	// Header carries the finalized pack header for stream jobs (the
	// receiver patches it at offset 0 after receiving all bytes).
	Header     []byte `json:"header,omitempty"`
	WebPrefix  string `json:"web_prefix,omitempty"`
	Engine     string `json:"engine,omitempty"`
	Name       string `json:"name,omitempty"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at,omitempty"`
}

// Wire messages for the WebSocket RPC transport.
type requestPayload struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type resultPayload struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

type streamHeadPayload struct {
	OK    bool            `json:"ok"`
	Meta  json.RawMessage `json:"meta,omitempty"`
	Error *RPCError       `json:"error,omitempty"`
}

type streamEndPayload struct {
	OK    bool      `json:"ok"`
	Error *RPCError `json:"error,omitempty"`
}

// ErrorPayload is the JSON body used by the HTTP transport for failures.
type ErrorPayload struct {
	Error *RPCError `json:"error"`
}
