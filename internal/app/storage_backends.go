package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	storageBackendKindS3     = "s3"
	storageBackendKindSMB    = "smb"
	storageBackendKindLocal  = "local"
	storageBackendKindRemote = "remote"
)

func normalizeStorageBackendKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case storageBackendKindSMB, "cifs":
		return storageBackendKindSMB
	case storageBackendKindS3, "object", "object_storage":
		return storageBackendKindS3
	case storageBackendKindLocal, "dir", "directory", "folder", "local_dir":
		return storageBackendKindLocal
	case storageBackendKindRemote, "node", "agent":
		return storageBackendKindRemote
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

var (
	errStorageBackendNotFound = errors.New("存储后端不存在")
	errStorageBackendDisabled = errors.New("存储后端已停用")
)

// StorageBackendConfig is the persisted configuration of one online-managed
// storage backend. SecretKey and Password are encrypted before being written to
// storage_backends.config and decrypted only in memory.
type StorageBackendConfig struct {
	// S3-compatible object storage
	Endpoint      string `json:"endpoint,omitempty"`
	Region        string `json:"region,omitempty"`
	Bucket        string `json:"bucket,omitempty"`
	Prefix        string `json:"prefix,omitempty"`
	AccessKey     string `json:"access_key,omitempty"`
	SecretKey     string `json:"secret_key,omitempty"`
	PathStyle     *bool  `json:"path_style,omitempty"`
	ArchiveDirect *bool  `json:"archive_direct,omitempty"`

	// SMB/CIFS share
	Host          string `json:"host,omitempty"`
	Port          int    `json:"port,omitempty"`
	Share         string `json:"share,omitempty"`
	BasePath      string `json:"base_path,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	Domain        string `json:"domain,omitempty"`
	PackLocalTemp *bool  `json:"pack_local_temp,omitempty"`

	// Local directory (for example a mounted NAS share or dedicated disk)
	RootPath string `json:"root_path,omitempty"`

	// Remote storage node (rmo node serve)
	NodeID                string   `json:"node_id,omitempty"`
	Token                 string   `json:"token,omitempty"`
	OldTokens             []string `json:"old_tokens,omitempty"`
	Root                  string   `json:"root,omitempty"`
	ConnectMode           string   `json:"connect_mode,omitempty"`
	PackMode              string   `json:"pack_mode,omitempty"`
	Proxy                 string   `json:"proxy,omitempty"`
	TLSInsecureSkipVerify bool     `json:"tls_insecure_skip_verify,omitempty"`
}

func (c StorageBackendConfig) usesPathStyle() bool {
	return c.PathStyle == nil || *c.PathStyle
}

func (c *StorageBackendConfig) setPathStyle(v bool) {
	c.PathStyle = &v
}

func effectiveBackendBool(v *bool, fallback bool) bool {
	if v != nil {
		return *v
	}
	return fallback
}

// StorageBackendView is the admin-facing view; secrets are never returned.
type StorageBackendView struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Enabled        bool   `json:"enabled"`
	Endpoint       string `json:"endpoint,omitempty"`
	Region         string `json:"region,omitempty"`
	Bucket         string `json:"bucket,omitempty"`
	Prefix         string `json:"prefix,omitempty"`
	AccessKey      string `json:"access_key,omitempty"`
	PathStyle      bool   `json:"path_style"`
	ArchiveDirect  bool   `json:"archive_direct"`
	HasSecretKey   bool   `json:"has_secret_key,omitempty"`
	Host           string `json:"host,omitempty"`
	Port           int    `json:"port,omitempty"`
	Share          string `json:"share,omitempty"`
	BasePath       string `json:"base_path,omitempty"`
	Username       string `json:"username,omitempty"`
	Domain         string `json:"domain,omitempty"`
	PackLocalTemp  bool   `json:"pack_local_temp"`
	HasPassword    bool   `json:"has_password,omitempty"`
	RootPath       string `json:"root_path,omitempty"`
	NodeID         string `json:"node_id,omitempty"`
	Root           string `json:"root,omitempty"`
	ConnectMode    string `json:"connect_mode,omitempty"`
	PackMode       string `json:"pack_mode,omitempty"`
	Proxy          string `json:"proxy,omitempty"`
	HasToken       bool   `json:"has_token,omitempty"`
	TLSInsecure    bool   `json:"tls_insecure_skip_verify,omitempty"`
	OldTokensCount int    `json:"old_tokens_count,omitempty"`
	ReverseOnline  bool   `json:"reverse_online,omitempty"`
	ReverseSince   int64  `json:"reverse_connected_at,omitempty"`
	IsDefault      bool   `json:"is_default,omitempty"`
	IsPrimary      bool   `json:"is_primary,omitempty"`
	GameCount      int    `json:"game_count"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

type s3Target struct {
	svc           *s3Service
	backendID     int64
	backendName   string
	bucket        string
	defaultPrefix string
}

type smbTarget struct {
	svc         *smbService
	backendID   int64
	backendName string
}

type localBackendTarget struct {
	backendID   int64
	backendName string
	rootPath    string
}

type backendRuntime struct {
	rec     StorageBackendRecord
	cfg     StorageBackendConfig
	s3      *s3Service
	smb     *smbService
	remote  *remoteTarget
	initErr error
}

func (c StorageBackendConfig) normalize(kind string) (StorageBackendConfig, error) {
	kind = normalizeStorageBackendKind(kind)
	switch kind {
	case storageBackendKindS3:
		c.Endpoint = strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
		if c.Endpoint == "" {
			return c, errors.New("对象存储 Endpoint 不能为空")
		}
		u, err := url.Parse(c.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return c, errors.New("对象存储 Endpoint 必须是 http:// 或 https:// 地址")
		}
		c.Region = strings.TrimSpace(c.Region)
		if c.Region == "" {
			c.Region = "garage"
		}
		c.Bucket = strings.TrimSpace(c.Bucket)
		if c.Bucket == "" {
			return c, errors.New("对象存储 Bucket 不能为空")
		}
		c.Prefix = normalizeObjectPrefix(c.Prefix)
		c.AccessKey = strings.TrimSpace(c.AccessKey)
		if c.AccessKey == "" {
			return c, errors.New("对象存储 Access Key 不能为空")
		}
		if c.SecretKey == "" {
			return c, errors.New("对象存储 Secret Key 不能为空")
		}
		if c.PathStyle == nil {
			c.setPathStyle(true)
		}
		c.PackLocalTemp = nil
		c.Host, c.Port, c.Share, c.BasePath, c.Username, c.Password, c.Domain, c.RootPath = "", 0, "", "", "", "", "", ""
		c.clearRemoteFields()
	case storageBackendKindSMB:
		c.Host = strings.TrimSpace(c.Host)
		c.Share = strings.Trim(strings.TrimSpace(c.Share), `\/`)
		c.BasePath = normalizeExtensionPath(c.BasePath)
		c.Username = strings.TrimSpace(c.Username)
		c.Domain = strings.TrimSpace(c.Domain)
		if c.Port == 0 {
			c.Port = 445
		}
		if c.Port < 1 || c.Port > 65535 {
			return c, errors.New("SMB 端口必须在 1-65535 之间")
		}
		if err := (smbBackendConfig{Host: c.Host, Port: c.Port, Share: c.Share, Username: c.Username}).validate(); err != nil {
			return c, err
		}
		c.Endpoint, c.Region, c.Bucket, c.Prefix, c.AccessKey, c.SecretKey, c.PathStyle = "", "", "", "", "", "", nil
		c.ArchiveDirect = nil
		c.RootPath = ""
		c.clearRemoteFields()
	case storageBackendKindLocal:
		c.RootPath = strings.TrimSpace(c.RootPath)
		if c.RootPath == "" {
			return c, errors.New("本地目录路径不能为空")
		}
		root, err := canonicalPath(c.RootPath)
		if err != nil || root == "." || root == filepathSeparator() {
			return c, errors.New("本地目录路径无效")
		}
		c.RootPath = root
		c.Endpoint, c.Region, c.Bucket, c.Prefix, c.AccessKey, c.SecretKey, c.PathStyle = "", "", "", "", "", "", nil
		c.ArchiveDirect, c.PackLocalTemp = nil, nil
		c.Host, c.Port, c.Share, c.BasePath, c.Username, c.Password, c.Domain = "", 0, "", "", "", "", ""
		c.clearRemoteFields()
	case storageBackendKindRemote:
		c.NodeID = strings.TrimSpace(c.NodeID)
		if c.NodeID == "" {
			return c, errors.New("节点 ID 不能为空")
		}
		c.Token = strings.TrimSpace(c.Token)
		if c.Token == "" {
			return c, errors.New("节点令牌不能为空")
		}
		seenOld := map[string]bool{c.Token: true}
		oldTokens := make([]string, 0, len(c.OldTokens))
		for _, tok := range c.OldTokens {
			tok = strings.TrimSpace(tok)
			if tok == "" || seenOld[tok] {
				continue
			}
			seenOld[tok] = true
			oldTokens = append(oldTokens, tok)
			if len(oldTokens) >= 8 {
				break
			}
		}
		c.OldTokens = oldTokens
		c.Endpoint = strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
		if c.Endpoint != "" {
			u, err := url.Parse(c.Endpoint)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return c, errors.New("节点地址必须是 http:// 或 https:// 地址")
			}
		}
		c.Root = strings.TrimSpace(c.Root)
		switch strings.ToLower(strings.TrimSpace(c.ConnectMode)) {
		case "", "auto":
			c.ConnectMode = "auto"
		case "forward":
			c.ConnectMode = "forward"
		case "reverse":
			c.ConnectMode = "reverse"
		default:
			return c, errors.New("连接模式必须是 auto、forward 或 reverse")
		}
		if c.ConnectMode != "reverse" && c.Endpoint == "" {
			return c, errors.New("正向连接需要填写节点地址")
		}
		switch strings.ToLower(strings.TrimSpace(c.PackMode)) {
		case "", "auto":
			c.PackMode = "auto"
		case "stream":
			c.PackMode = "stream"
		case "cached":
			c.PackMode = "cached"
		default:
			return c, errors.New("打包传输模式必须是 auto、stream 或 cached")
		}
		c.Proxy = strings.TrimSpace(c.Proxy)
		if c.Proxy != "" {
			pu, err := url.Parse(c.Proxy)
			if err != nil || pu.Host == "" || (pu.Scheme != "http" && pu.Scheme != "https" && pu.Scheme != "socks5" && pu.Scheme != "socks5h") {
				return c, errors.New("代理地址无效")
			}
		}
		c.Region, c.Bucket, c.Prefix, c.AccessKey, c.SecretKey, c.PathStyle = "", "", "", "", "", nil
		c.ArchiveDirect, c.PackLocalTemp = nil, nil
		c.Host, c.Port, c.Share, c.BasePath, c.Username, c.Password, c.Domain, c.RootPath = "", 0, "", "", "", "", "", ""
	default:
		return c, errors.New("不支持的存储后端类型")
	}
	return c, nil
}

func (c *StorageBackendConfig) clearRemoteFields() {
	c.NodeID, c.Token, c.Root, c.ConnectMode, c.PackMode, c.Proxy = "", "", "", "", "", ""
	c.TLSInsecureSkipVerify = false
}

func filepathSeparator() string {
	return string(os.PathSeparator)
}

func (a *App) encodeBackendConfig(cfg StorageBackendConfig) (string, error) {
	stored := cfg
	if stored.SecretKey != "" {
		enc, err := a.secretCipher.encrypt(stored.SecretKey)
		if err != nil {
			return "", err
		}
		stored.SecretKey = enc
	}
	if stored.Password != "" {
		enc, err := a.secretCipher.encrypt(stored.Password)
		if err != nil {
			return "", err
		}
		stored.Password = enc
	}
	if stored.Token != "" {
		enc, err := a.secretCipher.encrypt(stored.Token)
		if err != nil {
			return "", err
		}
		stored.Token = enc
	}
	if len(stored.OldTokens) > 0 {
		encrypted := make([]string, 0, len(stored.OldTokens))
		for _, tok := range stored.OldTokens {
			if tok == "" {
				continue
			}
			enc, err := a.secretCipher.encrypt(tok)
			if err != nil {
				return "", err
			}
			encrypted = append(encrypted, enc)
		}
		stored.OldTokens = encrypted
	}
	b, err := json.Marshal(stored)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (a *App) decodeBackendConfig(rec StorageBackendRecord) (StorageBackendConfig, error) {
	var cfg StorageBackendConfig
	if strings.TrimSpace(rec.ConfigJSON) != "" {
		if err := json.Unmarshal([]byte(rec.ConfigJSON), &cfg); err != nil {
			return cfg, err
		}
	}
	if cfg.SecretKey != "" {
		plain, err := a.secretCipher.decrypt(cfg.SecretKey)
		if err != nil {
			return cfg, err
		}
		cfg.SecretKey = plain
	}
	if cfg.Password != "" {
		plain, err := a.secretCipher.decrypt(cfg.Password)
		if err != nil {
			return cfg, err
		}
		cfg.Password = plain
	}
	if cfg.Token != "" {
		plain, err := a.secretCipher.decrypt(cfg.Token)
		if err != nil {
			return cfg, err
		}
		cfg.Token = plain
	}
	if len(cfg.OldTokens) > 0 {
		plainOld := make([]string, 0, len(cfg.OldTokens))
		for _, enc := range cfg.OldTokens {
			if enc == "" {
				continue
			}
			plain, err := a.secretCipher.decrypt(enc)
			if err != nil {
				return cfg, err
			}
			plainOld = append(plainOld, plain)
		}
		cfg.OldTokens = plainOld
	}
	return cfg, nil
}

func (a *App) backendView(rec StorageBackendRecord, cfg StorageBackendConfig, count int) StorageBackendView {
	v := StorageBackendView{
		ID: rec.ID, Name: rec.Name, Kind: normalizeStorageBackendKind(rec.Kind), Enabled: rec.Enabled,
		GameCount: count, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	}
	switch rec.Kind {
	case storageBackendKindS3:
		v.Endpoint, v.Region, v.Bucket, v.Prefix = cfg.Endpoint, cfg.Region, cfg.Bucket, cfg.Prefix
		v.AccessKey, v.PathStyle, v.HasSecretKey = cfg.AccessKey, cfg.usesPathStyle(), cfg.SecretKey != ""
		v.ArchiveDirect = effectiveBackendBool(cfg.ArchiveDirect, a.cfg.S3ArchiveDirect)
	case storageBackendKindSMB:
		v.Host, v.Port, v.Share, v.BasePath = cfg.Host, cfg.Port, cfg.Share, cfg.BasePath
		v.Username, v.Domain, v.HasPassword = cfg.Username, cfg.Domain, cfg.Password != ""
		v.PackLocalTemp = effectiveBackendBool(cfg.PackLocalTemp, a.cfg.SMBPackLocalTemp)
		if v.Port == 0 {
			v.Port = 445
		}
	case storageBackendKindLocal:
		v.RootPath = cfg.RootPath
	case storageBackendKindRemote:
		v.Endpoint = cfg.Endpoint
		v.NodeID = cfg.NodeID
		v.Root = cfg.Root
		v.ConnectMode = cfg.ConnectMode
		v.PackMode = cfg.PackMode
		v.Proxy = cfg.Proxy
		v.HasToken = cfg.Token != ""
		v.OldTokensCount = len(cfg.OldTokens)
		v.TLSInsecure = cfg.TLSInsecureSkipVerify
		if a.nodeHub != nil {
			if since, _, ok := a.nodeHub.sessionStatus(cfg.NodeID); ok {
				v.ReverseOnline = true
				v.ReverseSince = since.Unix()
			}
		}
	}
	return v
}

// reloadBackends rebuilds the in-memory backend service map from the database.
func (a *App) reloadBackends() error {
	recs, err := a.store.ListStorageBackends()
	if err != nil {
		return err
	}
	next := make(map[int64]*backendRuntime, len(recs))
	for _, rec := range recs {
		rt := &backendRuntime{rec: rec}
		rec.Kind = normalizeStorageBackendKind(rec.Kind)
		rt.rec = rec
		cfg, err := a.decodeBackendConfig(rec)
		if err != nil {
			rt.initErr = fmt.Errorf("decode config: %w", err)
			log.Printf("storage backend #%d (%s) config invalid (current storage secrets key fingerprint %s): %v", rec.ID, rec.Name, a.secretCipher.fingerprint, err)
			next[rec.ID] = rt
			continue
		}
		rt.cfg = cfg
		switch rec.Kind {
		case storageBackendKindS3:
			svc, err := a.newS3ServiceForBackend(cfg)
			if err != nil {
				rt.initErr = err
				log.Printf("storage backend #%d (%s) S3 init failed: %v", rec.ID, rec.Name, err)
			} else {
				rt.s3 = svc
			}
		case storageBackendKindSMB:
			svc, err := newSMBService(smbBackendConfig{
				Host: cfg.Host, Port: cfg.Port, Share: cfg.Share, BasePath: cfg.BasePath,
				Username: cfg.Username, Password: cfg.Password, Domain: cfg.Domain,
			}, rec.ID, a.cfg.EffectiveSMBPoolSize())
			if err != nil {
				rt.initErr = err
				log.Printf("storage backend #%d (%s) SMB init failed: %v", rec.ID, rec.Name, err)
			} else {
				svc.streamIdleTimeout = a.cfg.SMBStreamIdleTimeout()
				rt.smb = svc
			}
		case storageBackendKindRemote:
			target, err := newRemoteTarget(rec.ID, rec.Name, cfg, a.cfg)
			if err != nil {
				rt.initErr = err
				log.Printf("storage backend #%d (%s) remote init failed: %v", rec.ID, rec.Name, err)
			} else {
				rt.remote = target
			}
		}
		next[rec.ID] = rt
	}
	a.backendsMu.Lock()
	old := a.backends
	a.backends = next
	a.backendsMu.Unlock()
	for _, rt := range old {
		if rt.smb != nil {
			rt.smb.close()
		}
	}
	return nil
}

func (a *App) newS3ServiceForBackend(cfg StorageBackendConfig) (*s3Service, error) {
	scfg := a.cfg
	scfg.S3Endpoint = cfg.Endpoint
	scfg.S3Region = cfg.Region
	scfg.S3Bucket = cfg.Bucket
	scfg.S3Prefix = normalizeObjectPrefix(cfg.Prefix)
	scfg.S3AccessKey = cfg.AccessKey
	scfg.S3SecretKey = cfg.SecretKey
	scfg.S3PathStyle = cfg.usesPathStyle()
	return newS3Service(scfg)
}

func (a *App) backendRuntimeByID(id int64) (*backendRuntime, bool) {
	a.backendsMu.RLock()
	rt, ok := a.backends[id]
	a.backendsMu.RUnlock()
	return rt, ok
}

// resolveS3Target resolves backendID 0 (the environment-configured S3 backend)
// or an online-managed S3 backend record.
func (a *App) resolveS3Target(backendID int64) (*s3Target, error) {
	if backendID <= 0 {
		if a.s3 == nil || !a.cfg.S3Configured() {
			return nil, errObjectStorageNotConfigured
		}
		return &s3Target{
			svc:           a.s3,
			backendID:     0,
			backendName:   "default-s3",
			bucket:        a.cfg.S3Bucket,
			defaultPrefix: normalizeObjectPrefix(a.cfg.S3Prefix),
		}, nil
	}
	rt, ok := a.backendRuntimeByID(backendID)
	if !ok {
		return nil, errStorageBackendNotFound
	}
	if rt.rec.Kind != storageBackendKindS3 {
		return nil, errStorageBackendNotFound
	}
	if !rt.rec.Enabled {
		return nil, errStorageBackendDisabled
	}
	if rt.initErr != nil || rt.s3 == nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, rt.initErr)
	}
	return &s3Target{
		svc:           rt.s3,
		backendID:     rt.rec.ID,
		backendName:   rt.rec.Name,
		bucket:        rt.cfg.Bucket,
		defaultPrefix: normalizeObjectPrefix(rt.cfg.Prefix),
	}, nil
}

func (a *App) resolveSMBTarget(backendID int64) (*smbTarget, error) {
	if backendID <= 0 {
		return nil, errStorageBackendNotFound
	}
	rt, ok := a.backendRuntimeByID(backendID)
	if !ok {
		return nil, errStorageBackendNotFound
	}
	if rt.rec.Kind != storageBackendKindSMB {
		return nil, errStorageBackendNotFound
	}
	if !rt.rec.Enabled {
		return nil, errStorageBackendDisabled
	}
	if rt.initErr != nil || rt.smb == nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, rt.initErr)
	}
	return &smbTarget{svc: rt.smb, backendID: rt.rec.ID, backendName: rt.rec.Name}, nil
}

func (a *App) resolveLocalBackendTarget(backendID int64) (*localBackendTarget, error) {
	if backendID <= 0 {
		return nil, errStorageBackendNotFound
	}
	rt, ok := a.backendRuntimeByID(backendID)
	if !ok {
		return nil, errStorageBackendNotFound
	}
	if rt.rec.Kind != storageBackendKindLocal {
		return nil, errStorageBackendNotFound
	}
	if !rt.rec.Enabled {
		return nil, errStorageBackendDisabled
	}
	if rt.initErr != nil || strings.TrimSpace(rt.cfg.RootPath) == "" {
		if rt.initErr != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, rt.initErr)
		}
		return nil, errStorageUnavailable
	}
	return &localBackendTarget{backendID: rt.rec.ID, backendName: rt.rec.Name, rootPath: rt.cfg.RootPath}, nil
}

// relativeWithinRoot checks that p is inside root and returns the slash
// separated relative path ("" for root itself).
func relativeWithinRoot(root, p string) (string, bool) {
	rootAbs, err := filepath.Abs(normalizeLocalPathInput(root))
	if err != nil {
		return "", false
	}
	pAbs, err := filepath.Abs(normalizeLocalPathInput(p))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(rootAbs, pAbs)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." {
		return "", true
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func (a *App) defaultStorageBackendID() int64 {
	raw, err := a.store.GetAppSetting(settingDefaultStorageBackendID)
	if err != nil {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

func (a *App) setDefaultStorageBackendID(id int64) error {
	if id < 0 {
		id = 0
	}
	return a.store.SetAppSetting(settingDefaultStorageBackendID, strconv.FormatInt(id, 10))
}

// defaultStorageBackendRuntime returns the configured default backend row when
// one is set. found=false with err==nil means no explicit default is configured.
func (a *App) defaultStorageBackendRuntime() (*backendRuntime, bool, error) {
	id := a.defaultStorageBackendID()
	if id <= 0 {
		return nil, false, nil
	}
	rt, ok := a.backendRuntimeByID(id)
	if !ok {
		return nil, false, errStorageBackendNotFound
	}
	return rt, true, nil
}

func canonicalSMBRoot(backendID int64, rel string) string {
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	root := "smb://" + strconv.FormatInt(backendID, 10)
	if rel == "" {
		return root
	}
	return root + "/" + rel
}

func canonicalSMBWebRoot(backendID int64, rel, webPrefix string) string {
	root := canonicalSMBRoot(backendID, rel)
	webPrefix = normalizeObjectPrefix(webPrefix)
	if webPrefix == "" {
		return root
	}
	return root + "/" + webPrefix
}

func parseSMBRef(ref string) (backendID int64, rel string, ok bool) {
	ref = strings.TrimSpace(ref)
	if len(ref) < 6 || !strings.EqualFold(ref[:6], "smb://") {
		return 0, "", false
	}
	rest := strings.TrimLeft(ref[6:], "/")
	if rest == "" {
		return 0, "", false
	}
	idPart := rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		idPart = rest[:i]
		rel = normalizeExtensionPath(rest[i+1:])
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		return 0, "", false
	}
	return id, rel, true
}

func isSMBRootPath(p string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), "smb://")
}

func (a *App) writeBackendResolveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errObjectStorageNotConfigured):
		writeError(w, 400, "对象存储未配置")
	case errors.Is(err, errStorageBackendNotFound):
		writeError(w, 404, "存储后端不存在")
	case errors.Is(err, errStorageBackendDisabled):
		writeError(w, 400, "存储后端已停用")
	default:
		writeError(w, 503, "无法访问该存储源")
	}
}

func (a *App) backendName(id int64) string {
	if id <= 0 {
		return "default-s3"
	}
	if rt, ok := a.backendRuntimeByID(id); ok {
		return rt.rec.Name
	}
	return ""
}
