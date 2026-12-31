package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"rpgmaker-online/internal/nodeproto"
	"rpgmaker-online/internal/quickack"

	"github.com/BurntSushi/toml"
	"github.com/coder/websocket"
)

// nodeAgentConfig is the standalone configuration of `rmo node serve`.
// It deliberately has no database or manager settings: the node only exposes
// configured directories and pack conversion.
type nodeAgentConfig struct {
	NodeID        string            `toml:"node_id"`
	Token         string            `toml:"token"`
	OldTokens     []string          `toml:"old_tokens"`
	Listen        string            `toml:"listen"`
	TLSCert       string            `toml:"tls_cert"`
	TLSKey        string            `toml:"tls_key"`
	MainURL       string            `toml:"main_url"`
	Proxy         string            `toml:"proxy"`
	MainCAFile    string            `toml:"main_ca_file"`
	MainInsecure  bool              `toml:"main_insecure_skip_tls"`
	CacheDir      string            `toml:"cache_dir"`
	CacheMaxMB    int               `toml:"cache_max_mb"`
	CacheTTLHours int               `toml:"cache_ttl_hours"`
	Roots         map[string]string `toml:"roots"`
}

func defaultNodeAgentConfig() nodeAgentConfig {
	return nodeAgentConfig{CacheMaxMB: 2048, CacheTTLHours: 24}
}

func loadNodeAgentConfig(path string) (nodeAgentConfig, error) {
	cfg := defaultNodeAgentConfig()
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return cfg, err
	}
	base := filepath.Dir(path)
	cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	cfg.Token = strings.TrimSpace(cfg.Token)
	seenTokens := map[string]bool{}
	nextOld := []string{}
	for _, tok := range cfg.OldTokens {
		tok = strings.TrimSpace(tok)
		if tok == "" || tok == cfg.Token || seenTokens[tok] {
			continue
		}
		seenTokens[tok] = true
		nextOld = append(nextOld, tok)
	}
	cfg.OldTokens = nextOld
	cfg.Listen = strings.TrimSpace(cfg.Listen)
	cfg.MainURL = strings.TrimSpace(cfg.MainURL)
	cfg.Proxy = strings.TrimSpace(cfg.Proxy)
	if cfg.NodeID == "" {
		return cfg, errors.New("node_id 不能为空")
	}
	if cfg.Token == "" {
		return cfg, errors.New("token 不能为空")
	}
	if cfg.Listen == "" && cfg.MainURL == "" {
		return cfg, errors.New("listen 和 main_url 至少需要配置一个")
	}
	if (cfg.TLSCert == "") != (cfg.TLSKey == "") {
		return cfg, errors.New("tls_cert 和 tls_key 必须同时配置")
	}
	if cfg.MainURL != "" {
		u, err := url.Parse(cfg.MainURL)
		if err != nil || u.Host == "" || (u.Scheme != "ws" && u.Scheme != "wss") {
			return cfg, errors.New("main_url 必须是 ws:// 或 wss:// 地址")
		}
	}
	if cfg.Listen != "" {
		if _, _, err := net.SplitHostPort(cfg.Listen); err != nil {
			return cfg, fmt.Errorf("listen 地址无效：%w", err)
		}
	}
	if cfg.CacheMaxMB < 1 {
		cfg.CacheMaxMB = 2048
	}
	if cfg.CacheTTLHours < 1 {
		cfg.CacheTTLHours = 24
	}
	resolveFile := func(p string) string {
		p = strings.TrimSpace(p)
		if p != "" && !filepath.IsAbs(p) {
			return filepath.Join(base, p)
		}
		return p
	}
	cfg.TLSCert = resolveFile(cfg.TLSCert)
	cfg.TLSKey = resolveFile(cfg.TLSKey)
	cfg.MainCAFile = resolveFile(cfg.MainCAFile)
	if cfg.CacheDir == "" {
		cfg.CacheDir = filepath.Join(base, "node-pack-cache")
	} else if !filepath.IsAbs(cfg.CacheDir) {
		cfg.CacheDir = filepath.Join(base, cfg.CacheDir)
	}
	if abs, err := filepath.Abs(cfg.CacheDir); err == nil {
		cfg.CacheDir = abs
	}
	if len(cfg.Roots) == 0 {
		return cfg, errors.New("至少需要配置一个 roots 目录")
	}
	next := map[string]string{}
	for name, p := range cfg.Roots {
		name = strings.TrimSpace(name)
		if name == "" {
			return cfg, errors.New("roots 名称不能为空")
		}
		p = strings.TrimSpace(p)
		if p == "" {
			return cfg, fmt.Errorf("roots.%s 路径不能为空", name)
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(base, p)
		}
		abs, err := canonicalPath(p)
		if err != nil {
			return cfg, fmt.Errorf("roots.%s 路径无效：%w", name, err)
		}
		next[name] = abs
	}
	cfg.Roots = next
	return cfg, nil
}

func runNodeCLI(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, `Usage:
  rmo node serve -config <node.toml>
  rmo node version

A storage node exposes configured game directories and .rmopk conversion to
the main RMO server. It has no database, accounts, saves or web UI.`)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	switch args[0] {
	case "version":
		fmt.Print(formatBuildVersion(currentBuildInfo()))
		return 0
	case "serve":
		fs := flag.NewFlagSet("node serve", flag.ContinueOnError)
		cfgPath := fs.String("config", "", "path to node TOML config")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if strings.TrimSpace(*cfgPath) == "" {
			fmt.Fprintln(os.Stderr, "-config is required")
			return 2
		}
		if err := serveNode(*cfgPath); err != nil {
			log.Printf("node: %v", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown node command: %s\n", args[0])
		return 2
	}
}

func serveNode(configPath string) error {
	cfg, err := loadNodeAgentConfig(configPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.CacheDir, 0o755); err != nil {
		return fmt.Errorf("create cache dir: %w", err)
	}
	agent := newNodeAgent(cfg)
	agent.cleanupPackCache()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				agent.cleanupPackCache()
			}
		}
	}()
	var wg sync.WaitGroup
	errc := make(chan error, 4)

	if cfg.MainURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agent.runReverseLoop(ctx)
		}()
	}
	var srv *http.Server
	if cfg.Listen != "" {
		ln, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return fmt.Errorf("listen %s: %w", cfg.Listen, err)
		}
		ln = &quickAckListener{Listener: ln}
		if cfg.TLSCert != "" {
			cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
			if err != nil {
				_ = ln.Close()
				return fmt.Errorf("load TLS cert: %w", err)
			}
			ln = tls.NewListener(ln, &tls.Config{
				Certificates: []tls.Certificate{cert},
				MinVersion:   tls.VersionTLS12,
				NextProtos:   []string{"h2", "http/1.1"},
			})
		}
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
		srv = &http.Server{Handler: agent.httpHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, Protocols: protocols}
		go func() {
			scheme := "http"
			if cfg.TLSCert != "" {
				scheme = "https"
			}
			log.Printf("RMO storage node %s listening on %s://%s", cfg.NodeID, scheme, ln.Addr().String())
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				select {
				case errc <- err:
				default:
				}
			}
		}()
	} else if cfg.MainURL != "" {
		log.Printf("RMO storage node %s connecting to main %s", cfg.NodeID, cfg.MainURL)
	}
	if cfg.MainURL != "" && strings.HasPrefix(strings.ToLower(cfg.MainURL), "ws://") {
		log.Printf("node warning: main_url uses plaintext ws://; token and game data are not encrypted")
	}

	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sigc:
	case err := <-errc:
		cancel()
		if srv != nil {
			_ = srv.Close()
		}
		return err
	}
	cancel()
	if srv != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		shutdownCancel()
	}
	agent.closeAllPackJobs()
	wg.Wait()
	return nil
}

type nodeAgent struct {
	cfg      nodeAgentConfig
	roots    map[string]string
	rootList []nodeproto.RootInfo
	fsCache  map[string]*localGameFS

	jobsMu sync.Mutex
	jobs   map[string]*nodePackJob
}

func newNodeAgent(cfg nodeAgentConfig) *nodeAgent {
	a := &nodeAgent{cfg: cfg, roots: cfg.Roots, fsCache: map[string]*localGameFS{}, jobs: map[string]*nodePackJob{}}
	for name, root := range cfg.Roots {
		a.rootList = append(a.rootList, nodeproto.RootInfo{Name: name})
		a.fsCache[name] = newLocalGameFS(root, "")
	}
	sort.Slice(a.rootList, func(i, j int) bool { return a.rootList[i].Name < a.rootList[j].Name })
	return a
}

func (a *nodeAgent) resolveRoot(name string) (string, string, *localGameFS, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		if len(a.roots) == 1 {
			for k, v := range a.roots {
				return k, v, a.fsCache[k], nil
			}
		}
		return "", "", nil, nodeproto.Errorf(nodeproto.CodeInvalid, "需要指定根目录名称")
	}
	root, ok := a.roots[name]
	if !ok {
		return "", "", nil, nodeproto.Errorf(nodeproto.CodeNotFound, "存储节点上不存在根目录：%s", name)
	}
	return name, root, a.fsCache[name], nil
}

func (a *nodeAgent) rootFS(name string) (*localGameFS, error) {
	_, _, fs, err := a.resolveRoot(name)
	return fs, err
}

func nodeErr(err error) error {
	if err == nil {
		return nil
	}
	var re *nodeproto.RPCError
	if errors.As(err, &re) {
		return re
	}
	if errors.Is(err, errGameFileNotFound) {
		return nodeproto.Errorf(nodeproto.CodeNotFound, "%v", err)
	}
	if isStorageUnavailable(err) {
		return nodeproto.Errorf(nodeproto.CodeUnavailable, "%v", err)
	}
	if errors.Is(err, context.Canceled) {
		return nodeproto.Errorf(nodeproto.CodeUnavailable, "操作已取消")
	}
	return nodeproto.Errorf(nodeproto.CodeInternal, "%v", err)
}

func nodeRelPath(rootPath, rel string, allowRoot bool) (string, error) {
	clean, ok := cleanGameRel(rel)
	if !ok || (!allowRoot && clean == "") {
		return "", nodeproto.Errorf(nodeproto.CodeInvalid, "路径无效")
	}
	if clean == "" {
		return rootPath, nil
	}
	return filepath.Join(rootPath, filepath.FromSlash(clean)), nil
}

func nodeWriteFile(rootPath, rel string, offset int64, truncate bool, data []byte) error {
	abs, err := nodeRelPath(rootPath, rel, false)
	if err != nil {
		return err
	}
	if offset < 0 {
		return nodeproto.Errorf(nodeproto.CodeInvalid, "写入偏移无效")
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	flags := os.O_CREATE | os.O_WRONLY
	if truncate {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(abs, flags, 0o644)
	if err != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	_, werr := f.WriteAt(data, offset)
	cerr := f.Close()
	if werr != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, werr))
	}
	if cerr != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, cerr))
	}
	return nil
}

func nodeDeletePath(rootPath, rel string) error {
	abs, err := nodeRelPath(rootPath, rel, false)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(abs); err != nil {
		if os.IsNotExist(err) {
			return nodeproto.Errorf(nodeproto.CodeNotFound, "文件或目录不存在")
		}
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	if err := os.RemoveAll(abs); err != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	return nil
}

func nodeMovePath(rootPath, from, to string) error {
	src, err := nodeRelPath(rootPath, from, false)
	if err != nil {
		return err
	}
	dst, err := nodeRelPath(rootPath, to, false)
	if err != nil {
		return err
	}
	if src == dst {
		return nodeproto.Errorf(nodeproto.CodeInvalid, "源路径和目标路径相同")
	}
	if strings.HasPrefix(dst, src+string(os.PathSeparator)) {
		return nodeproto.Errorf(nodeproto.CodeInvalid, "不能移动到自身或其子目录")
	}
	if _, err := os.Lstat(src); err != nil {
		if os.IsNotExist(err) {
			return nodeproto.Errorf(nodeproto.CodeNotFound, "源文件或目录不存在")
		}
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	if err := os.Rename(src, dst); err != nil {
		return nodeErr(fmt.Errorf("%w: %v", errStorageUnavailable, err))
	}
	return nil
}

func (a *nodeAgent) infoResult() nodeproto.Info {
	files, bytes := a.packCacheUsage()
	return nodeproto.Info{
		NodeID: a.cfg.NodeID, Version: currentBuildInfo().Version, Roots: a.rootList,
		CacheFiles: files, CacheBytes: bytes, CacheMaxBytes: int64(a.cfg.CacheMaxMB) << 20,
	}
}

// listEntries is shared by the JSON RPC and HTTP transports so the HTTP path
// does not marshal params only to unmarshal them again.
func (a *nodeAgent) listEntries(ctx context.Context, root, rel string) (nodeproto.ListResult, error) {
	fs, err := a.rootFS(root)
	if err != nil {
		return nodeproto.ListResult{}, err
	}
	entries, err := fs.List(ctx, rel)
	if err != nil {
		return nodeproto.ListResult{}, nodeErr(err)
	}
	out := nodeproto.ListResult{Entries: make([]nodeproto.Entry, 0, len(entries))}
	for _, e := range entries {
		entry := nodeproto.Entry{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ETag: e.ETag}
		if !e.ModTime.IsZero() {
			entry.ModTime = e.ModTime.UnixNano()
		} else if !e.IsDir {
			// Metadata comes from the directory listing for local roots;
			// only fall back to a per-entry stat for sources that do not
			// provide it.
			if info, err := fs.Stat(ctx, joinGameRel(rel, e.Name)); err == nil {
				entry.Size = info.Size
				entry.ModTime = info.ModTime.UnixNano()
				entry.ETag = info.ETag
			}
		}
		out.Entries = append(out.Entries, entry)
	}
	return out, nil
}

func (a *nodeAgent) statFile(ctx context.Context, root, rel string) (nodeproto.FileMeta, error) {
	fs, err := a.rootFS(root)
	if err != nil {
		return nodeproto.FileMeta{}, err
	}
	info, err := fs.Stat(ctx, rel)
	if err != nil {
		return nodeproto.FileMeta{}, nodeErr(err)
	}
	return fileMetaFromInfo(info), nil
}

func (a *nodeAgent) readFileResult(ctx context.Context, root, rel string, limit int64) (nodeproto.ReadResult, error) {
	fs, err := a.rootFS(root)
	if err != nil {
		return nodeproto.ReadResult{}, err
	}
	data, err := fs.ReadFile(ctx, rel, limit)
	if err != nil {
		return nodeproto.ReadResult{}, nodeErr(err)
	}
	return nodeproto.ReadResult{Data: data}, nil
}

func (a *nodeAgent) openFileStream(ctx context.Context, root, rel string, offset, length int64) (any, io.ReadCloser, error) {
	fs, err := a.rootFS(root)
	if err != nil {
		return nil, nil, err
	}
	rc, info, err := fs.Open(ctx, rel, offset, length)
	if err != nil {
		return nil, nil, nodeErr(err)
	}
	return fileMetaFromInfo(info), rc, nil
}

func (a *nodeAgent) Unary(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case nodeproto.MethodInfo:
		return a.infoResult(), nil
	case nodeproto.MethodList:
		var p nodeproto.ListParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		return a.listEntries(ctx, p.Root, p.Path)
	case nodeproto.MethodStat:
		var p nodeproto.StatParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		return a.statFile(ctx, p.Root, p.Path)
	case nodeproto.MethodRead:
		var p nodeproto.ReadParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		return a.readFileResult(ctx, p.Root, p.Path, p.Limit)
	case nodeproto.MethodWrite:
		var p nodeproto.WriteParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		_, rootPath, _, err := a.resolveRoot(p.Root)
		if err != nil {
			return nil, err
		}
		if err := nodeWriteFile(rootPath, p.Path, p.Offset, p.Truncate, p.Data); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case nodeproto.MethodDelete:
		var p nodeproto.DeleteParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		_, rootPath, _, err := a.resolveRoot(p.Root)
		if err != nil {
			return nil, err
		}
		if err := nodeDeletePath(rootPath, p.Path); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case nodeproto.MethodMove:
		var p nodeproto.MoveParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		_, rootPath, _, err := a.resolveRoot(p.Root)
		if err != nil {
			return nil, err
		}
		if err := nodeMovePath(rootPath, p.From, p.To); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case nodeproto.MethodPackStart:
		var p nodeproto.PackRequest
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		job, err := a.startPack(p)
		if err != nil {
			return nil, err
		}
		return job.snapshot(), nil
	case nodeproto.MethodPackStatus:
		var p nodeproto.PackStatusParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		job, err := a.lookupJob(p.ID)
		if err != nil {
			return nil, err
		}
		return job.snapshot(), nil
	case nodeproto.MethodPackCancel:
		var p nodeproto.PackStatusParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		job, err := a.lookupJob(p.ID)
		if err != nil {
			return nil, err
		}
		job.cancelJob()
		return job.snapshot(), nil
	case nodeproto.MethodPackDelete:
		var p nodeproto.PackStatusParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		if err := a.deleteJob(p.ID); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	default:
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "未知方法：%s", method)
	}
}

func fileMetaFromInfo(info gameFileInfo) nodeproto.FileMeta {
	return nodeproto.FileMeta{Size: info.Size, ModTime: info.ModTime.UnixNano(), ETag: info.ETag}
}

func (a *nodeAgent) Stream(ctx context.Context, method string, params json.RawMessage) (any, io.ReadCloser, error) {
	switch method {
	case nodeproto.MethodOpen:
		var p nodeproto.OpenParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		return a.openFileStream(ctx, p.Root, p.Path, p.Offset, p.Length)
	case nodeproto.MethodPackStream:
		var p nodeproto.PackStatusParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		job, err := a.lookupJob(p.ID)
		if err != nil {
			return nil, nil, err
		}
		rc, err := job.attachStreamReader()
		if err != nil {
			return nil, nil, err
		}
		return struct{}{}, rc, nil
	case nodeproto.MethodPackDownload:
		var p nodeproto.PackDownloadParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, nil, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误")
		}
		job, err := a.lookupJob(p.ID)
		if err != nil {
			return nil, nil, err
		}
		return job.openDownload(p.Offset)
	default:
		return nil, nil, nodeproto.Errorf(nodeproto.CodeInvalid, "未知方法：%s", method)
	}
}

func constantTimeTokenEqual(got, want string) bool {
	if want == "" || len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (a *nodeAgent) tokenAccepted(token string) bool {
	if constantTimeTokenEqual(token, a.cfg.Token) {
		return true
	}
	for _, old := range a.cfg.OldTokens {
		if constantTimeTokenEqual(token, old) {
			return true
		}
	}
	return false
}

func (a *nodeAgent) packCacheUsage() (int, int64) {
	entries, err := os.ReadDir(a.cfg.CacheDir)
	if err != nil {
		return 0, 0
	}
	files := 0
	var total int64
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			files++
			total += info.Size()
		}
	}
	return files, total
}

// quickAckListener re-arms TCP_QUICKACK on accepted connections before the
// TLS listener wraps them, matching the client-side transport behaviour.
type quickAckListener struct {
	net.Listener
}

func (l *quickAckListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return quickack.Enable(conn), nil
}

var nodeStreamCopyPool = sync.Pool{
	New: func() any {
		b := make([]byte, 128<<10)
		return &b
	},
}

func copyNodeStream(w io.Writer, r io.Reader) (int64, error) {
	buf := nodeStreamCopyPool.Get().(*[]byte)
	defer nodeStreamCopyPool.Put(buf)
	return io.CopyBuffer(w, r, *buf)
}

// authHTTP checks the shared bearer token on the forward HTTP API.
func (a *nodeAgent) authHTTP(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return false
	}
	token := strings.TrimSpace(auth[len(prefix):])
	return a.tokenAccepted(token)
}

func (a *nodeAgent) httpHandler() http.Handler {
	mux := http.NewServeMux()
	handle := func(path string, fn func(http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if !a.authHTTP(r) {
				writeNodeHTTPError(w, http.StatusUnauthorized, nodeproto.Errorf(nodeproto.CodeForbidden, "认证失败"))
				return
			}
			fn(w, r)
		})
	}
	handle("/v1/info", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		writeNodeHTTPJSON(w, a.infoResult(), nil)
	})
	handle("/v1/fs/list", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := a.listEntries(r.Context(), q.Get("root"), q.Get("path"))
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/fs/stat", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := a.statFile(r.Context(), q.Get("root"), q.Get("path"))
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/fs/read", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.ParseInt(q.Get("limit"), 10, 64)
		res, err := a.readFileResult(r.Context(), q.Get("root"), q.Get("path"), limit)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/fs/open", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		offset, _ := strconv.ParseInt(q.Get("offset"), 10, 64)
		length, _ := strconv.ParseInt(q.Get("length"), 10, 64)
		if q.Get("length") == "" {
			length = -1
		}
		meta, body, err := a.openFileStream(r.Context(), q.Get("root"), q.Get("path"), offset, length)
		if err != nil {
			writeNodeHTTPError(w, nodeHTTPStatus(err), toNodeRPCError(err))
			return
		}
		defer body.Close()
		if fm, ok := meta.(nodeproto.FileMeta); ok {
			w.Header().Set("X-Rmo-Size", strconv.FormatInt(fm.Size, 10))
			w.Header().Set("X-Rmo-ModTime", strconv.FormatInt(fm.ModTime, 10))
			if fm.ETag != "" {
				w.Header().Set("X-Rmo-ETag", fm.ETag)
			}
			start := offset
			if start < 0 {
				start = 0
			}
			if start > fm.Size {
				start = fm.Size
			}
			remaining := fm.Size - start
			if length >= 0 && length < remaining {
				remaining = length
			}
			w.Header().Set("Content-Length", strconv.FormatInt(remaining, 10))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = copyNodeStream(w, body)
	})
	handle("/v1/fs/write", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		var req nodeproto.WriteParams
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
			writeNodeHTTPError(w, http.StatusBadRequest, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误"))
			return
		}
		raw, _ := json.Marshal(req)
		res, err := a.Unary(r.Context(), nodeproto.MethodWrite, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/fs/delete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		var req nodeproto.DeleteParams
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeNodeHTTPError(w, http.StatusBadRequest, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误"))
			return
		}
		raw, _ := json.Marshal(req)
		res, err := a.Unary(r.Context(), nodeproto.MethodDelete, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/fs/move", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		var req nodeproto.MoveParams
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeNodeHTTPError(w, http.StatusBadRequest, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误"))
			return
		}
		raw, _ := json.Marshal(req)
		res, err := a.Unary(r.Context(), nodeproto.MethodMove, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/pack/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		var req nodeproto.PackRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeNodeHTTPError(w, http.StatusBadRequest, nodeproto.Errorf(nodeproto.CodeInvalid, "请求格式错误"))
			return
		}
		raw, _ := json.Marshal(req)
		res, err := a.Unary(r.Context(), nodeproto.MethodPackStart, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/pack/status", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(nodeproto.PackStatusParams{ID: r.URL.Query().Get("id")})
		res, err := a.Unary(r.Context(), nodeproto.MethodPackStatus, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/pack/cancel", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		raw, _ := json.Marshal(nodeproto.PackStatusParams{ID: r.URL.Query().Get("id")})
		res, err := a.Unary(r.Context(), nodeproto.MethodPackCancel, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/pack/delete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeNodeHTTPError(w, http.StatusMethodNotAllowed, nodeproto.Errorf(nodeproto.CodeInvalid, "method not allowed"))
			return
		}
		raw, _ := json.Marshal(nodeproto.PackStatusParams{ID: r.URL.Query().Get("id")})
		res, err := a.Unary(r.Context(), nodeproto.MethodPackDelete, raw)
		writeNodeHTTPJSON(w, res, err)
	})
	handle("/v1/pack/stream", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(nodeproto.PackStatusParams{ID: r.URL.Query().Get("id")})
		_, body, err := a.Stream(r.Context(), nodeproto.MethodPackStream, raw)
		if err != nil {
			writeNodeHTTPError(w, nodeHTTPStatus(err), toNodeRPCError(err))
			return
		}
		defer body.Close()
		w.WriteHeader(http.StatusOK)
		_, _ = copyNodeStream(w, body)
	})
	handle("/v1/pack/download", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		offset, _ := strconv.ParseInt(q.Get("offset"), 10, 64)
		raw, _ := json.Marshal(nodeproto.PackDownloadParams{ID: q.Get("id"), Offset: offset})
		meta, body, err := a.Stream(r.Context(), nodeproto.MethodPackDownload, raw)
		if err != nil {
			writeNodeHTTPError(w, nodeHTTPStatus(err), toNodeRPCError(err))
			return
		}
		defer body.Close()
		if fm, ok := meta.(nodeproto.FileMeta); ok {
			w.Header().Set("X-Rmo-Size", strconv.FormatInt(fm.Size, 10))
			start := offset
			if start < 0 {
				start = 0
			}
			if start > fm.Size {
				start = fm.Size
			}
			w.Header().Set("Content-Length", strconv.FormatInt(fm.Size-start, 10))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = copyNodeStream(w, body)
	})
	return mux
}

func toNodeRPCError(err error) *nodeproto.RPCError {
	var re *nodeproto.RPCError
	if errors.As(err, &re) {
		return re
	}
	return &nodeproto.RPCError{Code: nodeproto.CodeInternal, Message: err.Error()}
}

func nodeHTTPStatus(err error) int {
	switch nodeproto.CodeOf(err) {
	case nodeproto.CodeNotFound:
		return http.StatusNotFound
	case nodeproto.CodeUnavailable:
		return http.StatusServiceUnavailable
	case nodeproto.CodeForbidden:
		return http.StatusUnauthorized
	case nodeproto.CodeConflict:
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func writeNodeHTTPError(w http.ResponseWriter, status int, rpcErr *nodeproto.RPCError) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(nodeproto.ErrorPayload{Error: rpcErr})
}

func writeNodeHTTPJSON(w http.ResponseWriter, res any, err error) {
	if err != nil {
		writeNodeHTTPError(w, nodeHTTPStatus(err), toNodeRPCError(err))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(res)
}

func (a *nodeAgent) runReverseLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		err := a.runReverseSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 10*time.Second {
			backoff = time.Second
		}
		if err != nil {
			log.Printf("node %s reverse connection failed: %v", a.cfg.NodeID, err)
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (a *nodeAgent) reverseHTTPClient() (*http.Client, error) {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if a.cfg.Proxy != "" {
		u, err := url.Parse(a.cfg.Proxy)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("invalid proxy URL: %s", a.cfg.Proxy)
		}
		transport.Proxy = http.ProxyURL(u)
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if a.cfg.MainCAFile != "" {
		pem, err := os.ReadFile(a.cfg.MainCAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("main_ca_file contains no certificates")
		}
		tlsCfg.RootCAs = pool
	}
	if a.cfg.MainInsecure {
		tlsCfg.InsecureSkipVerify = true
	}
	transport.TLSClientConfig = tlsCfg
	return &http.Client{Transport: transport}, nil
}

func (a *nodeAgent) runReverseSession(ctx context.Context) error {
	client, err := a.reverseHTTPClient()
	if err != nil {
		return err
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+a.cfg.Token)
	header.Set("X-Rmo-Node-ID", a.cfg.NodeID)
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, a.cfg.MainURL, &websocket.DialOptions{HTTPClient: client, HTTPHeader: header, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if resp != nil {
			return fmt.Errorf("dial main: %w (status %s)", err, resp.Status)
		}
		return fmt.Errorf("dial main: %w", err)
	}
	log.Printf("node %s connected to main via %s", a.cfg.NodeID, a.cfg.MainURL)
	// Reset backoff happens naturally in caller on long-lived session; run
	// until the connection closes or ctx is canceled.
	err = serveNodeWebSocket(ctx, conn, a)
	if err != nil && ctx.Err() == nil {
		return err
	}
	return err
}

func serveNodeWebSocket(ctx context.Context, conn *websocket.Conn, handler nodeproto.Handler) error {
	return nodeproto.ServeWebSocket(ctx, conn, handler)
}

// helper used by pack job readers and tests.
func randomNodeJobID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
