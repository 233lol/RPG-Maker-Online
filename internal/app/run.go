package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/synccli"
	"sync"
	"syscall"
	"time"
)

// Main runs the rmo server process.
func Main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-version", "--version":
			fmt.Print(formatBuildVersion(currentBuildInfo()))
			return
		case "pack":
			os.Exit(runPackCLI(os.Args[2:]))
		case "node":
			os.Exit(runNodeCLI(os.Args[2:]))
		case "user":
			os.Exit(runUserCLI(os.Args[2:]))
		case "backup":
			os.Exit(runBackupCLI(os.Args[2:]))
		case "restore":
			os.Exit(runRestoreCLI(os.Args[2:]))
		case "doctor":
			os.Exit(runDoctorCLI(os.Args[2:]))
		case "sync":
			os.Exit(synccli.Run(os.Args[2:]))
		}
	}
	cfg := config.LoadConfig()
	config.ConfigureLogging(cfg)
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		log.Fatalf("create data dir: %v", err)
	}
	store, err := OpenStoreWithOptions(cfg.DataDir, cfg.DatabaseURL, StoreOptions{ReadConns: cfg.DBReadConns, WriteConns: cfg.DBWriteConns})
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer store.Close()
	app, err := NewApp(cfg, store)
	if err != nil {
		log.Fatalf("init app (did you run frontend/runtime builds?): %v", err)
	}
	// Clean leftover temporary archives from interrupted uploads regardless of
	// the configured maintenance interval.
	app.cleanupArchiveUploadTemps(true)
	if app.s3 != nil {
		go app.runStartupS3Check()
	}
	var extraServers []*http.Server
	if cfg.PprofAddr != "" {
		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		pprofSrv := &http.Server{Addr: cfg.PprofAddr, Handler: pprofMux, ReadHeaderTimeout: 10 * time.Second}
		extraServers = append(extraServers, pprofSrv)
		go func() {
			slog.Info("pprof listening", "url", "http://"+cfg.PprofAddr+"/debug/pprof/")
			if err := pprofSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("pprof server failed", "error", err)
			}
		}()
	}
	if cfg.MetricsAddr != "" {
		metricsSrv := &http.Server{Addr: cfg.MetricsAddr, Handler: app.MetricsHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
		extraServers = append(extraServers, metricsSrv)
		go func() {
			slog.Info("metrics and health endpoints listening", "addr", cfg.MetricsAddr, "metrics", "/metrics", "healthz", "/healthz", "readyz", "/readyz")
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("metrics server failed", "error", err)
			}
		}()
	}
	if cfg.NodeAddr != "" {
		if (cfg.NodeTLSCert == "") != (cfg.NodeTLSKey == "") {
			log.Fatalf("node listener requires both -node-tls-cert and -node-tls-key (or neither)")
		}
		nodeLn, err := net.Listen("tcp", cfg.NodeAddr)
		if err != nil {
			log.Fatalf("listen node %s: %v", cfg.NodeAddr, err)
		}
		if cfg.NodeTLSCert != "" {
			cert, err := tls.LoadX509KeyPair(cfg.NodeTLSCert, cfg.NodeTLSKey)
			if err != nil {
				log.Fatalf("load node TLS cert: %v", err)
			}
			nodeLn = tls.NewListener(nodeLn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
		}
		nodeSrv := &http.Server{Addr: cfg.NodeAddr, Handler: app.nodeHub.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
		extraServers = append(extraServers, nodeSrv)
		go func() {
			scheme := "ws"
			if cfg.NodeTLSCert != "" {
				scheme = "wss"
			}
			slog.Info("storage node listener ready", "url", scheme+"://"+nodeLn.Addr().String()+nodeHubWSPath)
			if err := nodeSrv.Serve(nodeLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("storage node listener failed", "error", err)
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
	var janitorWG sync.WaitGroup
	startTask := func(name string, interval time.Duration, fn func()) {
		if interval <= 0 {
			log.Printf("%s maintenance disabled", name)
			return
		}
		janitorWG.Add(1)
		go func() {
			defer janitorWG.Done()
			fn()
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					fn()
				case <-janitorStop:
					return
				}
			}
		}()
	}
	startTask("cleanup", cfg.MaintenanceInterval(), app.runCleanupMaintenance)
	if cfg.AutoSnapshotHours > 0 {
		startTask("auto-snapshot", cfg.SnapshotCheckInterval(), app.runAutoSnapshotMaintenance)
	}
	if cfg.BackupHours > 0 {
		startTask("backup", cfg.BackupCheckInterval(), app.runBackupMaintenance)
	}
	if cfg.HealthCheckHours > 0 {
		startTask("health-check", cfg.MaintenanceInterval(), app.runHealthCheckMaintenance)
	}
	janitorDone := make(chan struct{})
	go func() {
		janitorWG.Wait()
		close(janitorDone)
	}()
	<-stop
	close(janitorStop)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("graceful HTTP shutdown: %v", err)
		_ = srv.Close()
	}
	for _, extra := range extraServers {
		if err := extra.Shutdown(ctx); err != nil {
			_ = extra.Close()
		}
	}
	select {
	case <-janitorDone:
	case <-ctx.Done():
		log.Printf("maintenance tasks did not finish before shutdown: %v", ctx.Err())
	}
}
