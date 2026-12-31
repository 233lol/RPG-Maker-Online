package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rpgmaker-online/internal/clientip"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/gamemeta"
	"rpgmaker-online/internal/httpcache"
	"rpgmaker-online/internal/ratelimit"
	"rpgmaker-online/internal/savecrypto"
	"rpgmaker-online/internal/securityheaders"
	"rpgmaker-online/internal/webassets"
)

// Config holds all runtime configuration; the implementation lives in
// internal/config and the alias keeps the app vocabulary stable.
type Config = config.Config

type App struct {
	cfg                    Config
	store                  *Store
	web                    fs.FS
	index                  []byte
	summaryCache           *lruCache[string, SaveSummary]
	gameDataCache          *lruCache[gameDataCacheKey, *gameData]
	gameDetailCache        *lruCache[gameDetailCacheKey, gameDetailStatic]
	bootCache              *lruCache[bootCacheKey, bootCacheEntry]
	staticTextCache        *lruCache[string, []byte]
	cheatFS                fs.FS
	cheatEmbedded          bool
	spaMu                  sync.RWMutex
	spaAssets              map[string]spaAsset
	indexAsset             spaAsset
	loginLimit             *ratelimit.LoginLimiter
	registerLimit          *ratelimit.RegisterLimiter
	s3                     *s3Service
	backupS3               *s3Service
	backendsMu             sync.RWMutex
	backends               map[int64]*backendRuntime
	secretCipher           *secretCipher
	backupMu               sync.Mutex
	backupState            backupRuntimeState
	uploadMu               sync.Mutex
	uploadJobs             map[int64]*s3UploadJob
	uploadJobHistory       []S3UploadProgress
	packCache              *packRuntimeCache
	nodeHub                *nodeHub
	primaryCache           *primaryCacheStore
	packMu                 sync.Mutex
	packJobs               map[int64]*packJob
	packJobHistory         []PackJob
	archiveUploadMu        sync.Mutex
	archiveUploadJobs      map[string]*archiveUploadJob
	archiveUploadHistory   []ArchiveUploadJob
	archiveUploadSessions  map[string]*archiveUploadSession
	scanJobsMu             sync.Mutex
	scanJobs               map[string]*gameScanJob
	healthJobsMu           sync.Mutex
	healthJobs             map[string]*gameHealthJob
	metaJobsMu             sync.Mutex
	metaJobs               map[string]*metadataRefreshJob
	nodeProbeMu            sync.Mutex
	nodeProbes             map[int64]remoteNodeProbe
	uploadSessionMu        sync.Mutex
	uploadSessionLocks     map[string]*uploadSessionLock
	maintenanceMu          sync.Mutex
	jobWG                  sync.WaitGroup
	restoreEpoch           atomic.Uint64
	bootGeneration         atomic.Uint64
	bootScopeMu            sync.Mutex
	bootScopes             map[bootCacheScope]uint64
	cheatDetectCache       *lruCache[string, bool]
	metadataFetcher        *gamemeta.Fetcher
	dlsiteImageFlight      flightGroup[[]byte]
	metrics                *metricsRegistry
	lastMaintenanceSuccess atomic.Int64
}

// startBackgroundJob tracks a long-running upload/pack job so restores can wait
// for it to stop before swapping the database.
func (a *App) startBackgroundJob(fn func()) {
	a.jobWG.Add(1)
	go func() {
		defer a.jobWG.Done()
		fn()
	}()
}

func (a *App) getCachedSummary(key string) (SaveSummary, bool) {
	if a.summaryCache == nil {
		return SaveSummary{}, false
	}
	return a.summaryCache.Get(key)
}

func (a *App) putCachedSummary(key string, s SaveSummary) {
	if a.summaryCache != nil {
		a.summaryCache.Put(key, s, 1)
	}
}

func (a *App) clearGameCaches() {
	if a.summaryCache != nil {
		a.summaryCache.Clear()
	}
	if a.gameDataCache != nil {
		a.gameDataCache.Clear()
	}
	if a.gameDetailCache != nil {
		a.gameDetailCache.Clear()
	}
	if a.staticTextCache != nil {
		a.staticTextCache.Clear()
	}
	if a.bootCache != nil {
		a.bootGeneration.Add(1)
		a.bootScopeMu.Lock()
		a.bootScopes = nil
		a.bootScopeMu.Unlock()
		a.bootCache.Clear()
	}
	if a.s3 != nil {
		a.s3.clearCaches()
	}
	a.backendsMu.RLock()
	for _, rt := range a.backends {
		if rt.s3 != nil {
			rt.s3.clearCaches()
		}
		if rt.remote != nil {
			rt.remote.clearCaches()
		}
	}
	a.backendsMu.RUnlock()
	if a.packCache != nil {
		a.packCache.clear()
	}
}

func (a *App) clearCheatDetectCache() {
	if a.cheatDetectCache != nil {
		a.cheatDetectCache.Clear()
	}
}

// invalidateBootCache drops cached boot payloads affected by a write. Both
// zero clears everything; a single zero acts as a wildcard for that user or
// game. Unrelated users/games keep their cached payloads because invalidation
// is tracked per scope instead of bumping one global generation.
func (a *App) invalidateBootCache(userID, gameID int64) {
	if userID == 0 && gameID == 0 {
		a.bootGeneration.Add(1)
		a.bootScopeMu.Lock()
		a.bootScopes = nil
		a.bootScopeMu.Unlock()
		if a.bootCache != nil {
			a.bootCache.Clear()
		}
		return
	}
	a.bootScopeMu.Lock()
	if a.bootScopes == nil {
		a.bootScopes = map[bootCacheScope]uint64{}
	}
	a.bootScopes[bootCacheScope{userID: userID, gameID: gameID}]++
	a.bootScopeMu.Unlock()
	if a.bootCache == nil {
		return
	}
	a.bootCache.DeleteFunc(func(k bootCacheKey) bool {
		if userID != 0 && k.userID != userID {
			return false
		}
		if gameID != 0 && k.gameID != gameID {
			return false
		}
		return true
	})
}

func (a *App) bootScopeVersion(userID, gameID int64) uint64 {
	if userID == 0 && gameID == 0 {
		return 0
	}
	a.bootScopeMu.Lock()
	v := a.bootScopes[bootCacheScope{userID: userID, gameID: gameID}]
	a.bootScopeMu.Unlock()
	return v
}

// bootCacheSig captures every scope that can invalidate a given user/game boot
// payload so a concurrent refill cannot store a stale entry.
func (a *App) bootCacheSig(userID, gameID int64) bootCacheSig {
	return bootCacheSig{
		global: a.bootGeneration.Load(),
		user:   a.bootScopeVersion(userID, 0),
		game:   a.bootScopeVersion(0, gameID),
		pair:   a.bootScopeVersion(userID, gameID),
	}
}

func (a *App) cheatInjectionEnabledCached(g Game) bool {
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		return false
	}
	ctx := context.Background()
	webRel := gameWebPrefix(g)
	disabled := a.gameCheatDisabled(g)
	cheatDir := a.cheatDirValid()
	embedded := a.embeddedCheatEnabled()
	if a.cheatDetectCache == nil {
		return a.computeGameCheatInjectionEnabled(g, gfs, ctx, webRel, disabled, cheatDir, embedded)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "g:%d:%s:%s:%t:%t:%t;", g.ID, gameStorageIdentity(g), webRel, disabled, cheatDir, embedded)
	for _, rel := range []string{
		joinGameRel(webRel, "cheat", "init", "import.js"),
		joinGameRel(webRel, "index.html"),
		joinGameRel(webRel, "js", "main.js"),
		joinGameRel(webRel, "FOSSILindex.html"),
	} {
		info, err := gfs.Stat(ctx, rel)
		if err != nil {
			if isStorageUnavailable(err) {
				return false
			}
			b.WriteString("m|")
			continue
		}
		fmt.Fprintf(&b, "%s:%d:%d:%s|", rel, info.Size, info.ModTime.UnixNano(), info.ETag)
	}
	key := b.String()
	if cached, ok := a.cheatDetectCache.Get(key); ok {
		return cached
	}
	enabled := a.computeGameCheatInjectionEnabled(g, gfs, ctx, webRel, disabled, cheatDir, embedded)
	a.cheatDetectCache.Put(key, enabled, 0)
	return enabled
}

func (a *App) computeGameCheatInjectionEnabled(g Game, gfs gameFS, ctx context.Context, webRel string, disabled, cheatDir, embedded bool) bool {
	if disabled {
		return false
	}
	hasCheat := cheatDir
	if !hasCheat {
		info, err := gfs.Stat(ctx, joinGameRel(webRel, "cheat", "init", "import.js"))
		hasCheat = err == nil && info.Size >= 0
	}
	if !hasCheat {
		hasCheat = embedded
	}
	if !hasCheat {
		return false
	}
	raw, err := gfs.ReadFile(ctx, joinGameRel(webRel, "index.html"), 8<<20)
	if err != nil {
		return false
	}
	return !cheatAlreadyReferenced(raw, gfs, webRel)
}

// encryptStoredSavesAsync encrypts any save blobs that are still plaintext
// after startup or a backup restore when save encryption is configured.
func splitSaveEncryptionOldKeys(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ';' }) {
		if key := strings.TrimSpace(part); key != "" {
			out = append(out, key)
		}
	}
	return out
}

func (a *App) encryptStoredSavesAsync() {
	if strings.TrimSpace(a.cfg.SaveEncryptionKey) == "" {
		return
	}
	a.startBackgroundJob(func() {
		n, err := a.store.EncryptExistingSaveBlobs()
		if err != nil {
			log.Printf("encrypt existing save blobs: %v", err)
			return
		}
		if n > 0 {
			log.Printf("encrypted %d existing save blob(s) at rest", n)
		}
	})
}

func (a *App) clearCaches() {
	a.clearGameCaches()
	a.clearCheatDetectCache()
	a.loginLimit.Reset()
	a.registerLimit.Reset()
}

func NewApp(cfg Config, store *Store) (*App, error) {
	store.SetStorageLimits(cfg.StorageLimits())
	store.SetRetentionLimits(cfg.RetentionLimits())
	cheatFS, cheatEmbedded := webassets.CheatFS()
	ttl := time.Duration(cfg.CacheTTLMinutes) * time.Minute
	a := &App{
		cfg: cfg, store: store, web: webassets.AdminDistFS(),
		metadataFetcher:       gamemeta.NewFetcher(cfg.MetadataProxy),
		summaryCache:          newLRUCache[string, SaveSummary](2000, 0, ttl),
		gameDataCache:         newLRUCache[gameDataCacheKey, *gameData](256, 0, 0),
		gameDetailCache:       newLRUCache[gameDetailCacheKey, gameDetailStatic](512, 0, ttl),
		bootCache:             newLRUCache[bootCacheKey, bootCacheEntry](0, bootCacheMaxTotal, ttl),
		staticTextCache:       newLRUCache[string, []byte](256, 16<<20, 0),
		cheatDetectCache:      newLRUCache[string, bool](512, 0, 0),
		cheatFS:               cheatFS,
		cheatEmbedded:         cheatEmbedded,
		loginLimit:            ratelimit.NewLoginLimiter(),
		registerLimit:         ratelimit.NewRegisterLimiter(cfg.RegisterMaxPerHour),
		uploadJobs:            map[int64]*s3UploadJob{},
		packCache:             newPackRuntimeCache(cfg),
		primaryCache:          newPrimaryCacheStore(filepath.Join(cfg.DataDir, "primary-cache")),
		packJobs:              map[int64]*packJob{},
		archiveUploadJobs:     map[string]*archiveUploadJob{},
		archiveUploadSessions: map[string]*archiveUploadSession{},
		scanJobs:              map[string]*gameScanJob{},
		healthJobs:            map[string]*gameHealthJob{},
		metaJobs:              map[string]*metadataRefreshJob{},
		nodeProbes:            map[int64]remoteNodeProbe{},
		metrics:               newMetricsRegistry(),
	}
	if cfg.S3Configured() {
		svc, err := newS3Service(cfg)
		if err != nil {
			log.Printf("S3 storage unavailable: %v", err)
		} else {
			a.s3 = svc
		}
	}
	if cfg.BackupS3Configured() {
		if strings.TrimSpace(cfg.S3Endpoint) == "" || strings.TrimSpace(cfg.S3AccessKey) == "" || strings.TrimSpace(cfg.S3SecretKey) == "" {
			return nil, errors.New("backup S3 target requires -s3-endpoint, -s3-access-key and -s3-secret-key")
		}
		// Reuse the S3 endpoint/region/credentials with a separate client scoped
		// to the backup bucket, independent from the game storage bucket.
		bcfg := cfg
		bcfg.S3Bucket = cfg.BackupS3Bucket
		bcfg.S3Prefix = cfg.BackupS3Prefix
		svc, err := newS3Service(bcfg)
		if err != nil {
			return nil, fmt.Errorf("backup S3 service: %w", err)
		}
		a.backupS3 = svc
	}
	cipher, err := loadSecretCipher(cfg)
	if err != nil {
		return nil, fmt.Errorf("storage secrets: %w", err)
	}
	a.secretCipher = cipher
	oldSaveKeys := splitSaveEncryptionOldKeys(cfg.SaveEncryptionOldKeys)
	if strings.TrimSpace(cfg.SaveEncryptionKey) == "" && len(oldSaveKeys) > 0 {
		return nil, errors.New("save encryption old keys require -save-encryption-key / RMO_SAVE_ENCRYPTION_KEY")
	}
	if key := strings.TrimSpace(cfg.SaveEncryptionKey); key != "" {
		saveCipher, err := savecrypto.New(key)
		if err != nil {
			return nil, fmt.Errorf("save encryption: %w", err)
		}
		store.SetSaveCipher(saveCipher)
	}
	if len(oldSaveKeys) > 0 {
		oldCiphers := make([]*savecrypto.Cipher, 0, len(oldSaveKeys))
		for _, key := range oldSaveKeys {
			c, err := savecrypto.New(key)
			if err != nil {
				return nil, fmt.Errorf("save encryption old key: %w", err)
			}
			oldCiphers = append(oldCiphers, c)
		}
		store.SetSaveOldCiphers(oldCiphers)
	}
	a.nodeHub = newNodeHub(a)
	a.backends = map[int64]*backendRuntime{}
	if err := a.reloadBackends(); err != nil {
		log.Printf("load storage backends failed: %v", err)
	}
	idx, err := fs.ReadFile(a.web, "index.html")
	if err != nil {
		return nil, err
	}
	a.index = idx
	a.indexAsset = spaAsset{data: idx, ct: "text/html; charset=utf-8", etag: httpcache.DataETag(idx)}
	a.spaAssets = map[string]spaAsset{}
	a.loadPersistedArchiveUploadSessions()
	store.setBootInvalidator(a.invalidateBootCache)
	a.encryptStoredSavesAsync()
	return a, nil
}

func hostOnly(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		hostport = h
	}
	hostport = strings.Trim(hostport, "[]")
	hostport = strings.TrimSuffix(hostport, ".")
	return strings.ToLower(hostport)
}

// gameKeyFromHost returns the game key when the request targets a game subdomain.
func (a *App) gameKeyFromHost(hostport string) (string, bool) {
	host := hostOnly(hostport)
	suffix := "." + a.cfg.GameBaseDomain
	if a.cfg.GameBaseDomain == "" || !strings.HasSuffix(host, suffix) {
		return "", false
	}
	key := strings.TrimSuffix(host, suffix)
	if key == "" || strings.Contains(key, ".") {
		return "", false
	}
	return key, true
}

func validGameRouteKey(key string) bool {
	if key == "" || len(key) > 64 || key == "." || key == ".." {
		return false
	}
	for _, r := range key {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// gameRouteFromPath matches <prefix>/<game-key>/<rest>. rest is empty when
// the request omitted the trailing slash (the caller redirects so relative
// asset URLs resolve inside the game prefix).
func (a *App) gameRouteFromPath(p string) (key, base, rest string, ok bool) {
	prefix := a.cfg.EffectiveGamePathPrefix()
	if !strings.HasPrefix(p, prefix+"/") {
		return "", "", "", false
	}
	tail := strings.TrimPrefix(p, prefix+"/")
	if i := strings.IndexByte(tail, '/'); i >= 0 {
		key, rest = tail[:i], tail[i:]
	} else {
		key = tail
	}
	if !validGameRouteKey(key) {
		return "", "", "", false
	}
	return key, prefix + "/" + key, rest, true
}

type localizedResponseWriter struct {
	http.ResponseWriter
	locale    string
	status    int
	bytes     int64
	wantsGzip bool
}

func (w *localizedResponseWriter) Locale() string  { return w.locale }
func (w *localizedResponseWriter) WantsGzip() bool { return w.wantsGzip }

func (w *localizedResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *localizedResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *localizedResponseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// applyAPIResponseTimeouts bounds how long an API request may take to read its
// body and write its response, preventing slow clients from holding
// connections indefinitely. Large backup upload/download endpoints get a
// longer allowance. Timeouts are configurable in minutes.
// applySmallResponseTimeout bounds small HTML/JSON/CSS/runtime-asset responses
// without cutting off large streamed game file downloads.
func (a *App) applySmallResponseTimeout(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(a.cfg.APITimeout())
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)
}

func (a *App) applyAPIResponseTimeouts(w http.ResponseWriter, r *http.Request) {
	readTimeout, writeTimeout := a.cfg.APITimeout(), a.cfg.APITimeout()
	switch r.URL.Path {
	case "/api/v1/admin/restore":
		readTimeout, writeTimeout = a.cfg.LongOperationTimeout(), a.cfg.APITimeout()
	case "/api/v1/admin/games/upload":
		readTimeout, writeTimeout = a.cfg.ArchiveUploadTimeout(), a.cfg.LongOperationTimeout()
	case "/api/v1/admin/backup":
		readTimeout, writeTimeout = a.cfg.APITimeout(), a.cfg.LongOperationTimeout()
	default:
		if strings.HasPrefix(r.URL.Path, "/api/v1/admin/games/") && strings.HasSuffix(r.URL.Path, "/download") {
			readTimeout, writeTimeout = a.cfg.APITimeout(), a.cfg.LongOperationTimeout()
		}
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(readTimeout))
	_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
}

func requestLocale(r *http.Request) string {
	lang := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Accept-Language"), ",")[0]))
	if strings.HasPrefix(lang, "en") {
		return "en"
	}
	return "zh"
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	surface := a.requestSurface(r)
	requestID := randomToken(9)
	w.Header().Set("X-Request-ID", requestID)
	lw := &localizedResponseWriter{ResponseWriter: w, locale: requestLocale(r), wantsGzip: httpcache.AcceptsGzip(r)}
	if a.metrics != nil {
		a.metrics.requestStarted(surface)
	}
	defer func() {
		status := lw.status
		if status == 0 {
			status = http.StatusOK
		}
		dur := time.Since(start)
		if a.metrics != nil {
			a.metrics.requestFinished(surface, r.Method, status, dur)
		}
		a.logRequest(r, surface, requestID, status, lw.bytes, dur)
	}()
	w = lw
	if a.cfg.HostRoutingEnabled() {
		if key, ok := a.gameKeyFromHost(r.Host); ok {
			a.serveGameHost(w, r, key, "", false)
			return
		}
	}
	if a.cfg.PathRoutingEnabled() {
		if key, base, rest, ok := a.gameRouteFromPath(r.URL.Path); ok {
			if rest == "" {
				target := base + "/"
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, target, http.StatusPermanentRedirect)
				return
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = rest
			r2.URL.RawPath = ""
			a.serveGameHost(w, r2, key, base, true)
			return
		}
	}
	a.serveManager(w, r)
}

func (a *App) serveManager(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	securityheaders.ApplyManagerSecurityHeaders(h, a.requestSecure(r))
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/v1/") {
		h.Set("Cache-Control", "no-store")
		a.applyAPIResponseTimeouts(w, r)
		if r2, ok := a.authorizeAccessToken(w, r); ok {
			r = r2
			a.routeAPI(w, r)
		}
		return
	}
	if strings.HasPrefix(p, "/launch/") {
		a.handleLaunch(w, r)
		return
	}
	a.serveSPA(w, r)
}

func (a *App) routeAPI(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch p {
	case "/api/v1/status":
		a.handleStatus(w, r)
		return
	case "/api/v1/setup":
		a.handleSetup(w, r)
		return
	case "/api/v1/login":
		a.handleLogin(w, r)
		return
	case "/api/v1/login/totp":
		a.handleLoginTOTP(w, r)
		return
	case "/api/v1/logout":
		a.handleLogout(w, r)
		return
	case "/api/v1/me":
		a.handleMe(w, r)
		return
	case "/api/v1/me/password":
		a.handleChangePassword(w, r)
		return
	case "/api/v1/me/storage":
		a.handleMeStorage(w, r)
		return
	case "/api/v1/me/profile":
		a.handleMeProfile(w, r)
		return
	case "/api/v1/me/avatar":
		a.handleMeAvatar(w, r)
		return
	case "/api/v1/register":
		a.handleRegister(w, r)
		return
	}
	if p == "/api/v1/me/sessions" || strings.HasPrefix(p, "/api/v1/me/sessions/") {
		a.handleMeSessions(w, r)
		return
	}
	if p == "/api/v1/me/tokens" || strings.HasPrefix(p, "/api/v1/me/tokens/") {
		a.handleMeTokens(w, r)
		return
	}
	if strings.HasPrefix(p, "/api/v1/me/totp/") {
		a.handleMeTOTP(w, r)
		return
	}
	if p == "/api/v1/stats/playtime" {
		a.handlePlaytimeStats(w, r)
		return
	}
	if p == "/api/v1/me/achievements" {
		a.handleMeAchievements(w, r)
		return
	}
	if p == "/api/v1/announcements" {
		a.handleAnnouncements(w, r)
		return
	}
	if p == "/api/v1/games" || strings.HasPrefix(p, "/api/v1/games/") {
		if p == "/api/v1/games" || p == "/api/v1/games/" {
			a.apiGames(w, r)
		} else {
			a.apiGame(w, r)
		}
		return
	}
	if strings.HasPrefix(p, "/api/v1/users/") {
		a.handleUserProfile(w, r)
		return
	}
	if p == "/api/v1/collections" || strings.HasPrefix(p, "/api/v1/collections/") {
		a.handleCollections(w, r)
		return
	}
	if strings.HasPrefix(p, "/api/v1/admin/") {
		a.apiAdmin(w, r)
		return
	}
	writeError(w, 404, "接口不存在")
}

type spaAsset struct {
	data []byte
	ct   string
	etag string
}

func (a *App) serveSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := path.Clean("/" + r.URL.Path)
	if unsafePath(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(p, "/api/") || p == "/launch" {
		http.NotFound(w, r)
		return
	}
	rel := strings.TrimPrefix(p, "/")
	if rel != "" && rel != "." {
		asset, ok := a.cachedSPAAsset(rel, p)
		if ok {
			httpcache.ServeBytesCachedWithKey(w, r, path.Base(rel), asset.data, asset.ct, spaCacheControl(p), asset.etag, "spa|"+rel+"|"+asset.etag)
			return
		}
		if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/runtime/") {
			http.NotFound(w, r)
			return
		}
	}
	httpcache.ServeBytesCachedWithKey(w, r, "index.html", a.indexAsset.data, a.indexAsset.ct, "no-cache", a.indexAsset.etag, "spa|index.html|"+a.indexAsset.etag)
}

func spaCacheControl(p string) string {
	if strings.HasPrefix(p, "/assets/") {
		return "public, max-age=31536000, immutable"
	}
	return "no-cache"
}

// cachedSPAAsset loads an embedded manager asset once and reuses its bytes,
// content type and ETag for subsequent requests. Misses are not cached.
func (a *App) cachedSPAAsset(rel, p string) (spaAsset, bool) {
	a.spaMu.RLock()
	asset, ok := a.spaAssets[rel]
	a.spaMu.RUnlock()
	if ok {
		return asset, true
	}
	b, err := fs.ReadFile(a.web, rel)
	if err != nil {
		return spaAsset{}, false
	}
	asset = spaAsset{data: b, ct: contentTypeFor(rel), etag: httpcache.DataETag(b)}
	a.spaMu.Lock()
	if a.spaAssets == nil {
		a.spaAssets = map[string]spaAsset{}
	}
	if existing, exists := a.spaAssets[rel]; exists {
		asset = existing
	} else {
		a.spaAssets[rel] = asset
	}
	a.spaMu.Unlock()
	return asset, true
}

func portOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "8080"
	}
	return p
}

// requestSecure reports whether the client reached us over HTTPS. Forwarded
// proto headers are honored only when the direct peer is a trusted proxy.
func (a *App) requestSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if len(a.cfg.TrustedProxies) == 0 {
		return false
	}
	remote, ok := clientip.ParseAddrToken(r.RemoteAddr)
	if !ok || !clientip.IsTrustedProxy(remote, a.cfg.TrustedProxies) {
		return false
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.LastIndex(proto, ","); i >= 0 {
		proto = proto[i+1:]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}
