package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rpgmaker-online/internal/nodeproto"
	"rpgmaker-online/internal/quickack"
)

// nodeClient is the transport-neutral view of a storage node. Forward mode
// implements it over plain HTTP(S); reverse mode implements it over the
// multiplexed WebSocket session initiated by the node.
type nodeClient interface {
	Info(ctx context.Context) (nodeproto.Info, error)
	List(ctx context.Context, root, path string) ([]gameDirEntry, error)
	Stat(ctx context.Context, root, path string) (gameFileInfo, error)
	Open(ctx context.Context, root, path string, offset, length int64) (io.ReadCloser, gameFileInfo, error)
	ReadFile(ctx context.Context, root, path string, limit int64) ([]byte, error)
	PackStart(ctx context.Context, req nodeproto.PackRequest) (nodeproto.PackJob, error)
	PackStatus(ctx context.Context, id string) (nodeproto.PackJob, error)
	PackCancel(ctx context.Context, id string) error
	PackDelete(ctx context.Context, id string) error
	PackStream(ctx context.Context, id string) (io.ReadCloser, error)
	PackDownload(ctx context.Context, id string, offset int64) (io.ReadCloser, int64, error)
	Write(ctx context.Context, root, path string, offset int64, truncate bool, data []byte) error
	Delete(ctx context.Context, root, path string) error
	Move(ctx context.Context, root, from, to string) error
}

// nodeStorageErr maps protocol/transport failures onto the storage error
// vocabulary used by the rest of the app (404 vs 503).
func nodeStorageErr(err error) error {
	if err == nil {
		return nil
	}
	// Already mapped errors must stay idempotent: callers at several layers
	// wrap each other's results, and losing errGameFileNotFound would turn a
	// missing remote file into a 503.
	if errors.Is(err, errGameFileNotFound) || isStorageUnavailable(err) {
		return err
	}
	var re *nodeproto.RPCError
	if errors.As(err, &re) {
		switch re.Code {
		case nodeproto.CodeNotFound:
			return fmt.Errorf("%w: %s", errGameFileNotFound, re.Message)
		case nodeproto.CodeUnavailable, nodeproto.CodeForbidden, nodeproto.CodeInternal:
			return fmt.Errorf("%w: %s", errStorageUnavailable, re.Message)
		default:
			return errors.New(re.Message)
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	return fmt.Errorf("%w: %v", errStorageUnavailable, err)
}

// ---------- forward HTTP(S) client ----------

type httpNodeClient struct {
	base  string
	token string
	hc    *http.Client
}

func newHTTPNodeClient(endpoint, token, proxy string, insecureSkipVerify bool) (*httpNodeClient, error) {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		return nil, errors.New("远程存储后端未配置 address")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("远程存储后端 address 必须是 http:// 或 https:// 地址")
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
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
		MaxConnsPerHost:       128,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		// A custom DialContext disables automatic HTTP/2 unless this is set;
		// HTTPS nodes can multiplex concurrent asset range requests on one
		// connection.
		ForceAttemptHTTP2: true,
	}
	if proxy = strings.TrimSpace(proxy); proxy != "" {
		pu, err := url.Parse(proxy)
		if err != nil || pu.Host == "" {
			return nil, errors.New("远程存储后端代理地址无效")
		}
		transport.Proxy = http.ProxyURL(pu)
	}
	if insecureSkipVerify {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
	}
	return &httpNodeClient{base: endpoint, token: token, hc: &http.Client{Transport: transport}}, nil
}

func (c *httpNodeClient) newRequest(ctx context.Context, method, path string, query url.Values, body io.Reader) (*http.Request, error) {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func decodeNodeHTTPError(resp *http.Response) error {
	var payload nodeproto.ErrorPayload
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if json.Unmarshal(data, &payload) == nil && payload.Error != nil {
		return payload.Error
	}
	msg := strings.TrimSpace(string(data))
	if msg == "" {
		msg = resp.Status
	}
	return &nodeproto.RPCError{Code: nodeCodeFromHTTPStatus(resp.StatusCode), Message: msg}
}

func nodeCodeFromHTTPStatus(code int) string {
	switch code {
	case http.StatusNotFound:
		return nodeproto.CodeNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return nodeproto.CodeForbidden
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return nodeproto.CodeUnavailable
	case http.StatusConflict:
		return nodeproto.CodeConflict
	case http.StatusBadRequest:
		return nodeproto.CodeInvalid
	default:
		return nodeproto.CodeInternal
	}
}

func (c *httpNodeClient) callJSON(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = strings.NewReader(string(raw))
	}
	req, err := c.newRequest(ctx, method, path, query, rdr)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nodeStorageErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nodeStorageErr(decodeNodeHTTPError(resp))
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
			return nodeStorageErr(err)
		}
	}
	return nil
}

func (c *httpNodeClient) openStream(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, nodeStorageErr(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, nodeStorageErr(decodeNodeHTTPError(resp))
	}
	return resp, nil
}

func (c *httpNodeClient) Info(ctx context.Context) (nodeproto.Info, error) {
	var out nodeproto.Info
	err := c.callJSON(ctx, http.MethodGet, "/v1/info", nil, nil, &out)
	return out, err
}

func (c *httpNodeClient) List(ctx context.Context, root, path string) ([]gameDirEntry, error) {
	q := url.Values{}
	q.Set("root", root)
	q.Set("path", path)
	var out nodeproto.ListResult
	if err := c.callJSON(ctx, http.MethodGet, "/v1/fs/list", q, nil, &out); err != nil {
		return nil, nodeStorageErr(err)
	}
	entries := make([]gameDirEntry, 0, len(out.Entries))
	for _, e := range out.Entries {
		entries = append(entries, gameDirEntry{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: time.Unix(0, e.ModTime), ETag: e.ETag})
	}
	return entries, nil
}

func (c *httpNodeClient) Stat(ctx context.Context, root, path string) (gameFileInfo, error) {
	q := url.Values{}
	q.Set("root", root)
	q.Set("path", path)
	var out nodeproto.FileMeta
	if err := c.callJSON(ctx, http.MethodGet, "/v1/fs/stat", q, nil, &out); err != nil {
		return gameFileInfo{}, nodeStorageErr(err)
	}
	return gameFileInfo{Size: out.Size, ModTime: time.Unix(0, out.ModTime), ETag: out.ETag}, nil
}

// readNodeStreamFile reads up to limit bytes from an opened node stream and
// closes it. Node reads use the raw streaming endpoint instead of the legacy
// JSON/base64 fs.read RPC so large files avoid 33% encoding overhead.
func readNodeStreamFile(rc io.ReadCloser, limit int64) ([]byte, error) {
	defer rc.Close()
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit))
	if err != nil {
		return nil, nodeStorageErr(err)
	}
	return data, nil
}

func (c *httpNodeClient) ReadFile(ctx context.Context, root, path string, limit int64) ([]byte, error) {
	rc, _, err := c.Open(ctx, root, path, 0, -1)
	if err != nil {
		return nil, err
	}
	return readNodeStreamFile(rc, limit)
}

func (c *httpNodeClient) Open(ctx context.Context, root, path string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	q := url.Values{}
	q.Set("root", root)
	q.Set("path", path)
	if offset > 0 {
		q.Set("offset", strconv.FormatInt(offset, 10))
	}
	if length >= 0 {
		q.Set("length", strconv.FormatInt(length, 10))
	}
	resp, err := c.openStream(ctx, "/v1/fs/open", q)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	info := gameFileInfo{Size: parseInt64(resp.Header.Get("X-Rmo-Size")), ETag: resp.Header.Get("X-Rmo-ETag")}
	if ms := parseInt64(resp.Header.Get("X-Rmo-ModTime")); ms != 0 {
		info.ModTime = time.Unix(0, ms)
	}
	return resp.Body, info, nil
}

func (c *httpNodeClient) PackStart(ctx context.Context, req nodeproto.PackRequest) (nodeproto.PackJob, error) {
	var out nodeproto.PackJob
	err := c.callJSON(ctx, http.MethodPost, "/v1/pack/start", nil, req, &out)
	return out, nodeStorageErr(err)
}

func (c *httpNodeClient) PackStatus(ctx context.Context, id string) (nodeproto.PackJob, error) {
	q := url.Values{}
	q.Set("id", id)
	var out nodeproto.PackJob
	err := c.callJSON(ctx, http.MethodGet, "/v1/pack/status", q, nil, &out)
	return out, nodeStorageErr(err)
}

func (c *httpNodeClient) PackCancel(ctx context.Context, id string) error {
	q := url.Values{}
	q.Set("id", id)
	return nodeStorageErr(c.callJSON(ctx, http.MethodPost, "/v1/pack/cancel", q, nil, nil))
}

func (c *httpNodeClient) PackDelete(ctx context.Context, id string) error {
	q := url.Values{}
	q.Set("id", id)
	return nodeStorageErr(c.callJSON(ctx, http.MethodPost, "/v1/pack/delete", q, nil, nil))
}

func (c *httpNodeClient) PackStream(ctx context.Context, id string) (io.ReadCloser, error) {
	q := url.Values{}
	q.Set("id", id)
	resp, err := c.openStream(ctx, "/v1/pack/stream", q)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (c *httpNodeClient) PackDownload(ctx context.Context, id string, offset int64) (io.ReadCloser, int64, error) {
	q := url.Values{}
	q.Set("id", id)
	if offset > 0 {
		q.Set("offset", strconv.FormatInt(offset, 10))
	}
	resp, err := c.openStream(ctx, "/v1/pack/download", q)
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, parseInt64(resp.Header.Get("X-Rmo-Size")), nil
}

func (c *httpNodeClient) Write(ctx context.Context, root, path string, offset int64, truncate bool, data []byte) error {
	req := nodeproto.WriteParams{Root: root, Path: path, Offset: offset, Truncate: truncate, Data: data}
	return nodeStorageErr(c.callJSON(ctx, http.MethodPost, "/v1/fs/write", nil, req, nil))
}

func (c *httpNodeClient) Delete(ctx context.Context, root, path string) error {
	req := nodeproto.DeleteParams{Root: root, Path: path}
	return nodeStorageErr(c.callJSON(ctx, http.MethodPost, "/v1/fs/delete", nil, req, nil))
}

func (c *httpNodeClient) Move(ctx context.Context, root, from, to string) error {
	req := nodeproto.MoveParams{Root: root, From: from, To: to}
	return nodeStorageErr(c.callJSON(ctx, http.MethodPost, "/v1/fs/move", nil, req, nil))
}

func parseInt64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

// ---------- reverse WebSocket client ----------

type wsNodeClient struct {
	c *nodeproto.Client
}

func (w *wsNodeClient) Info(ctx context.Context) (nodeproto.Info, error) {
	var out nodeproto.Info
	err := w.c.Call(ctx, nodeproto.MethodInfo, struct{}{}, &out)
	return out, nodeStorageErr(err)
}

func (w *wsNodeClient) List(ctx context.Context, root, path string) ([]gameDirEntry, error) {
	var out nodeproto.ListResult
	if err := w.c.Call(ctx, nodeproto.MethodList, nodeproto.ListParams{Root: root, Path: path}, &out); err != nil {
		return nil, nodeStorageErr(err)
	}
	entries := make([]gameDirEntry, 0, len(out.Entries))
	for _, e := range out.Entries {
		entries = append(entries, gameDirEntry{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: time.Unix(0, e.ModTime), ETag: e.ETag})
	}
	return entries, nil
}

func (w *wsNodeClient) Stat(ctx context.Context, root, path string) (gameFileInfo, error) {
	var out nodeproto.FileMeta
	if err := w.c.Call(ctx, nodeproto.MethodStat, nodeproto.StatParams{Root: root, Path: path}, &out); err != nil {
		return gameFileInfo{}, nodeStorageErr(err)
	}
	return gameFileInfo{Size: out.Size, ModTime: time.Unix(0, out.ModTime), ETag: out.ETag}, nil
}

func (w *wsNodeClient) ReadFile(ctx context.Context, root, path string, limit int64) ([]byte, error) {
	rc, _, err := w.Open(ctx, root, path, 0, -1)
	if err != nil {
		return nil, err
	}
	return readNodeStreamFile(rc, limit)
}

func (w *wsNodeClient) Open(ctx context.Context, root, path string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	st, err := w.c.OpenStream(ctx, nodeproto.MethodOpen, nodeproto.OpenParams{Root: root, Path: path, Offset: offset, Length: length})
	if err != nil {
		return nil, gameFileInfo{}, nodeStorageErr(err)
	}
	var meta nodeproto.FileMeta
	if err := st.Meta(&meta); err != nil {
		_ = st.Close()
		return nil, gameFileInfo{}, nodeStorageErr(err)
	}
	return st, gameFileInfo{Size: meta.Size, ModTime: time.Unix(0, meta.ModTime), ETag: meta.ETag}, nil
}

func (w *wsNodeClient) PackStart(ctx context.Context, req nodeproto.PackRequest) (nodeproto.PackJob, error) {
	var out nodeproto.PackJob
	err := w.c.Call(ctx, nodeproto.MethodPackStart, req, &out)
	return out, nodeStorageErr(err)
}

func (w *wsNodeClient) PackStatus(ctx context.Context, id string) (nodeproto.PackJob, error) {
	var out nodeproto.PackJob
	err := w.c.Call(ctx, nodeproto.MethodPackStatus, nodeproto.PackStatusParams{ID: id}, &out)
	return out, nodeStorageErr(err)
}

func (w *wsNodeClient) PackCancel(ctx context.Context, id string) error {
	var out nodeproto.PackJob
	return nodeStorageErr(w.c.Call(ctx, nodeproto.MethodPackCancel, nodeproto.PackStatusParams{ID: id}, &out))
}

func (w *wsNodeClient) PackDelete(ctx context.Context, id string) error {
	var out struct{}
	return nodeStorageErr(w.c.Call(ctx, nodeproto.MethodPackDelete, nodeproto.PackStatusParams{ID: id}, &out))
}

func (w *wsNodeClient) PackStream(ctx context.Context, id string) (io.ReadCloser, error) {
	st, err := w.c.OpenStream(ctx, nodeproto.MethodPackStream, nodeproto.PackStatusParams{ID: id})
	if err != nil {
		return nil, nodeStorageErr(err)
	}
	return st, nil
}

func (w *wsNodeClient) PackDownload(ctx context.Context, id string, offset int64) (io.ReadCloser, int64, error) {
	st, err := w.c.OpenStream(ctx, nodeproto.MethodPackDownload, nodeproto.PackDownloadParams{ID: id, Offset: offset})
	if err != nil {
		return nil, 0, nodeStorageErr(err)
	}
	var meta nodeproto.FileMeta
	if err := st.Meta(&meta); err != nil {
		_ = st.Close()
		return nil, 0, nodeStorageErr(err)
	}
	return st, meta.Size, nil
}

func (w *wsNodeClient) Write(ctx context.Context, root, path string, offset int64, truncate bool, data []byte) error {
	var out struct{}
	err := w.c.Call(ctx, nodeproto.MethodWrite, nodeproto.WriteParams{Root: root, Path: path, Offset: offset, Truncate: truncate, Data: data}, &out)
	return nodeStorageErr(err)
}

func (w *wsNodeClient) Delete(ctx context.Context, root, path string) error {
	var out struct{}
	err := w.c.Call(ctx, nodeproto.MethodDelete, nodeproto.DeleteParams{Root: root, Path: path}, &out)
	return nodeStorageErr(err)
}

func (w *wsNodeClient) Move(ctx context.Context, root, from, to string) error {
	var out struct{}
	err := w.c.Call(ctx, nodeproto.MethodMove, nodeproto.MoveParams{Root: root, From: from, To: to}, &out)
	return nodeStorageErr(err)
}

var _ nodeClient = (*httpNodeClient)(nil)
var _ nodeClient = (*wsNodeClient)(nil)
