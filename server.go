package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"
)

type App struct {
	cfg                   Config
	store                 *Store
	web                   fs.FS
	index                 []byte
	summaryCache          *lruCache[string, SaveSummary]
	gameDataMu            sync.RWMutex
	gameDataCache         map[gameDataCacheKey]*gameData
	bootCache             *lruCache[bootCacheKey, bootCacheEntry]
	cheatFS               fs.FS
	cheatEmbedded         bool
	spaMu                 sync.RWMutex
	spaAssets             map[string]spaAsset
	indexAsset            spaAsset
	loginMu               sync.Mutex
	loginAttempts         map[string]*loginAttempt
	registerMu            sync.Mutex
	registerAttempts      map[string][]time.Time
	s3                    *s3Service
	uploadMu              sync.Mutex
	uploadJobs            map[int64]*s3UploadJob
	packCache             *packRuntimeCache
	packMu                sync.Mutex
	packJobs              map[int64]*packJob
	archiveUploadMu       sync.Mutex
	archiveUploadJobs     map[string]*archiveUploadJob
	archiveUploadSessions map[string]*archiveUploadSession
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
	a.gameDataMu.Lock()
	a.gameDataCache = map[gameDataCacheKey]*gameData{}
	a.gameDataMu.Unlock()
	if a.bootCache != nil {
		a.bootCache.Clear()
	}
	if a.s3 != nil {
		a.s3.clearCaches()
	}
	if a.packCache != nil {
		a.packCache.clear()
	}
}

func (a *App) invalidateBootCache(userID, gameID int64) {
	if a.bootCache == nil {
		return
	}
	if userID == 0 && gameID == 0 {
		a.bootCache.Clear()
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

func (a *App) clearCaches() {
	a.clearGameCaches()
	a.loginMu.Lock()
	a.loginAttempts = map[string]*loginAttempt{}
	a.loginMu.Unlock()
}

func NewApp(cfg Config, store *Store) (*App, error) {
	store.SetStorageLimits(cfg.storageLimits())
	cheatFS, cheatEmbedded := embeddedCheatFS()
	ttl := time.Duration(cfg.CacheTTLMinutes) * time.Minute
	a := &App{
		cfg: cfg, store: store, web: adminDistFS(),
		summaryCache:          newLRUCache[string, SaveSummary](2000, 0, ttl),
		gameDataCache:         map[gameDataCacheKey]*gameData{},
		bootCache:             newLRUCache[bootCacheKey, bootCacheEntry](0, bootCacheMaxTotal, ttl),
		cheatFS:               cheatFS,
		cheatEmbedded:         cheatEmbedded,
		loginAttempts:         map[string]*loginAttempt{},
		registerAttempts:      map[string][]time.Time{},
		uploadJobs:            map[int64]*s3UploadJob{},
		packCache:             newPackRuntimeCache(cfg),
		packJobs:              map[int64]*packJob{},
		archiveUploadJobs:     map[string]*archiveUploadJob{},
		archiveUploadSessions: map[string]*archiveUploadSession{},
	}
	if cfg.s3Configured() {
		svc, err := newS3Service(cfg)
		if err != nil {
			log.Printf("S3 storage unavailable: %v", err)
		} else {
			a.s3 = svc
		}
	}
	idx, err := fs.ReadFile(a.web, "index.html")
	if err != nil {
		return nil, err
	}
	a.index = idx
	a.indexAsset = spaAsset{data: idx, ct: "text/html; charset=utf-8", etag: dataETag(idx)}
	a.spaAssets = map[string]spaAsset{}
	store.setBootInvalidator(a.invalidateBootCache)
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
	prefix := a.cfg.gamePathPrefix()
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
	locale string
}

func (w *localizedResponseWriter) Locale() string { return w.locale }

func (w *localizedResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// applyAPIResponseTimeouts bounds how long an API request may take to read its
// body and write its response, preventing slow clients from holding
// connections indefinitely. Large backup upload/download endpoints get a
// longer allowance. Timeouts are configurable in minutes.
func (a *App) applyAPIResponseTimeouts(w http.ResponseWriter, r *http.Request) {
	readTimeout, writeTimeout := a.cfg.apiTimeout(), a.cfg.apiTimeout()
	switch r.URL.Path {
	case "/api/v1/admin/restore":
		readTimeout, writeTimeout = a.cfg.longOperationTimeout(), a.cfg.apiTimeout()
	case "/api/v1/admin/games/upload":
		readTimeout, writeTimeout = a.cfg.archiveUploadTimeout(), a.cfg.longOperationTimeout()
	case "/api/v1/admin/backup":
		readTimeout, writeTimeout = a.cfg.apiTimeout(), a.cfg.longOperationTimeout()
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
	w = &localizedResponseWriter{ResponseWriter: w, locale: requestLocale(r)}
	if a.cfg.hostRoutingEnabled() {
		if key, ok := a.gameKeyFromHost(r.Host); ok {
			a.serveGameHost(w, r, key, "", false)
			return
		}
	}
	if a.cfg.pathRoutingEnabled() {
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
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/v1/") {
		h.Set("Cache-Control", "no-store")
		a.applyAPIResponseTimeouts(w, r)
		a.routeAPI(w, r)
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
	case "/api/v1/register":
		a.handleRegister(w, r)
		return
	}
	if p == "/api/v1/me/sessions" || strings.HasPrefix(p, "/api/v1/me/sessions/") {
		a.handleMeSessions(w, r)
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
			serveBytesCached(w, r, path.Base(rel), asset.data, asset.ct, spaCacheControl(p), asset.etag)
			return
		}
		if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/runtime/") {
			http.NotFound(w, r)
			return
		}
	}
	serveBytesCached(w, r, "index.html", a.indexAsset.data, a.indexAsset.ct, "no-cache", a.indexAsset.etag)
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
	asset = spaAsset{data: b, ct: contentTypeFor(rel), etag: dataETag(b)}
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

func main() {
	if len(os.Args) > 1 && os.Args[1] == "pack" {
		os.Exit(runPackCLI(os.Args[2:]))
	}
	cfg := loadConfig()
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		log.Fatalf("create data dir: %v", err)
	}
	store, err := OpenStoreWithOptions(cfg.DataDir, cfg.DatabaseURL, StoreOptions{ReadConns: cfg.DBReadConns})
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer store.Close()
	app, err := NewApp(cfg, store)
	if err != nil {
		log.Fatalf("init app (did you run frontend/runtime builds?): %v", err)
	}
	// Scan for leftover temporary archives from interrupted uploads. Age-based
	// cleanup runs in the maintenance loop as well.
	if app.cfg.MaintenanceMinutes > 0 {
		app.cleanupArchiveUploadTemps(true)
	}
	if app.s3 != nil {
		go app.runStartupS3Check()
	}
	if cfg.PprofAddr != "" {
		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		go func() {
			log.Printf("pprof listening on http://%s/debug/pprof/", cfg.PprofAddr)
			if err := http.ListenAndServe(cfg.PprofAddr, pprofMux); err != nil {
				log.Printf("pprof server: %v", err)
			}
		}()
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.Addr, err)
	}
	go func() {
		log.Printf("RPG Maker Online listening on http://%s", ln.Addr().String())
		log.Printf("Manager: http://localhost:%s  Game origins: http://<game-key>.%s:%s", portOf(ln.Addr().String()), cfg.GameBaseDomain, portOf(ln.Addr().String()))
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	janitorStop := make(chan struct{})
	janitorDone := make(chan struct{})
	maintenanceInterval := cfg.maintenanceInterval()
	if maintenanceInterval <= 0 {
		close(janitorDone)
		log.Printf("periodic background maintenance disabled (-maintenance-minutes 0)")
	} else {
		go func() {
			defer close(janitorDone)
			runMaintenance := func() {
				if err := store.CleanupExpired(); err != nil {
					log.Printf("cleanup expired auth artifacts: %v", err)
				}
				if err := store.CleanupOrphanBlobs(); err != nil {
					log.Printf("cleanup orphan save blobs: %v", err)
				}
				app.cleanupExpiredUploads()
				app.cleanupExpiredPackJobs()
				app.cleanupExpiredArchiveUploadJobs()
				app.cleanupExpiredArchiveUploadSessions()
				app.cleanupArchiveUploadTemps(false)
				if app.cfg.AutoSnapshotHours > 0 {
					if n, err := app.RunAutoSnapshots(time.Now()); err != nil {
						log.Printf("automatic save snapshots: %v", err)
					} else if n > 0 {
						log.Printf("created %d automatic save snapshot(s)", n)
					}
				}
				if app.cfg.HistoryMaxAgeDays > 0 {
					if n, err := store.PruneOldRevisions(time.Duration(app.cfg.HistoryMaxAgeDays)*24*time.Hour, now()); err != nil {
						log.Printf("prune old save revisions: %v", err)
					} else if n > 0 {
						log.Printf("pruned %d old save revision(s)", n)
					}
				}
				if app.cfg.EventRetentionDays > 0 {
					cutoff := time.Now().AddDate(0, 0, -app.cfg.EventRetentionDays).Unix()
					if n, err := store.PruneOldEvents(cutoff); err != nil {
						log.Printf("prune old runtime events: %v", err)
					} else if n > 0 {
						log.Printf("pruned %d old runtime event(s)", n)
					}
				}
				if app.cfg.PlaytimeRetentionDays > 0 {
					cutoffDay := time.Now().AddDate(0, 0, -app.cfg.PlaytimeRetentionDays).Format("2006-01-02")
					if n, err := store.PruneOldPlaytime(cutoffDay); err != nil {
						log.Printf("prune old playtime rows: %v", err)
					} else if n > 0 {
						log.Printf("pruned %d old playtime row(s)", n)
					}
				}
				if app.cfg.AuditRetentionDays > 0 {
					cutoff := time.Now().AddDate(0, 0, -app.cfg.AuditRetentionDays).Unix()
					if n, err := store.PruneOldAuditLogs(cutoff); err != nil {
						log.Printf("prune old audit logs: %v", err)
					} else if n > 0 {
						log.Printf("pruned %d old audit log(s)", n)
					}
				}
				if app.cfg.BackupHours > 0 {
					if path, err := app.RunScheduledBackup(time.Now()); err != nil {
						log.Printf("scheduled database backup: %v", err)
					} else if path != "" {
						log.Printf("database backup written: %s", path)
					}
				}
			}
			runMaintenance()
			ticker := time.NewTicker(maintenanceInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					runMaintenance()
				case <-janitorStop:
					return
				}
			}
		}()
	}
	<-stop
	close(janitorStop)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("graceful HTTP shutdown: %v", err)
		_ = srv.Close()
	}
	select {
	case <-janitorDone:
	case <-ctx.Done():
		log.Printf("maintenance tasks did not finish before shutdown: %v", ctx.Err())
	}
}

func portOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "8080"
	}
	return p
}
