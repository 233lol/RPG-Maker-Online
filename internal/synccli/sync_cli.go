package synccli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/savepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type syncCLIOptions struct {
	server string
	token  string
	game   string
	dir    string
	mode   string
	prefer string
	dryRun bool
}

type syncRemoteSave struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Version int64  `json:"version"`
	Deleted bool   `json:"deleted"`
}

type syncLocalSave struct {
	Name   string
	Path   string
	Data   []byte
	SHA256 string
}

func Run(args []string) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var opts syncCLIOptions
	fs.StringVar(&opts.server, "server", firstNonEmpty(os.Getenv("RMO_SYNC_SERVER"), os.Getenv("RMO_PUBLIC_URL"), "http://127.0.0.1:8080"), "manager server URL")
	fs.StringVar(&opts.token, "token", firstNonEmpty(os.Getenv("RMO_SYNC_TOKEN"), os.Getenv("RMO_ACCESS_TOKEN")), "personal access token (rmo_pat_...)")
	fs.StringVar(&opts.game, "game", "", "game key or numeric game ID")
	fs.StringVar(&opts.dir, "dir", "", "local save directory to sync")
	fs.StringVar(&opts.mode, "mode", "both", "sync direction: both | push | pull")
	fs.StringVar(&opts.prefer, "prefer", "", "conflict resolution: local | remote (default: report conflicts)")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "show planned operations without uploading/downloading")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "error: sync does not take positional arguments")
		return 2
	}
	if strings.TrimSpace(opts.token) == "" {
		fmt.Fprintln(os.Stderr, "error: -token (or RMO_SYNC_TOKEN / RMO_ACCESS_TOKEN) is required")
		return 2
	}
	if strings.TrimSpace(opts.game) == "" || strings.TrimSpace(opts.dir) == "" {
		fmt.Fprintln(os.Stderr, `Usage: rmo sync -server <url> -token <rmo_pat_...> -game <key|id> -dir <save dir> [-mode both|push|pull] [-prefer local|remote] [-dry-run]`)
		return 2
	}
	opts.mode = strings.ToLower(strings.TrimSpace(opts.mode))
	if opts.mode != "both" && opts.mode != "push" && opts.mode != "pull" {
		fmt.Fprintf(os.Stderr, "error: invalid -mode %q\n", opts.mode)
		return 2
	}
	opts.prefer = strings.ToLower(strings.TrimSpace(opts.prefer))
	if opts.prefer != "" && opts.prefer != "local" && opts.prefer != "remote" {
		fmt.Fprintf(os.Stderr, "error: invalid -prefer %q\n", opts.prefer)
		return 2
	}
	opts.server = strings.TrimRight(strings.TrimSpace(opts.server), "/")
	if st, err := os.Stat(opts.dir); err != nil || !st.IsDir() {
		fmt.Fprintf(os.Stderr, "error: save directory not found: %s\n", opts.dir)
		return 1
	}
	gameID, err := syncResolveGame(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	results, err := runSaveSync(opts, gameID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if results.conflicts > 0 || results.errors > 0 {
		return 1
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func syncHTTP(opts syncCLIOptions, method, path string, body io.Reader, contentType string) ([]byte, int, error) {
	req, err := http.NewRequest(method, opts.server+path, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+opts.token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

func syncAPIError(data []byte, status int, fallback string) error {
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
		return fmt.Errorf("%s (HTTP %d)", payload.Error, status)
	}
	if fallback != "" {
		return fmt.Errorf("%s (HTTP %d)", fallback, status)
	}
	return fmt.Errorf("HTTP %d", status)
}

func syncResolveGame(opts syncCLIOptions) (int64, error) {
	want := strings.TrimSpace(opts.game)
	if id, err := strconv.ParseInt(want, 10, 64); err == nil && id > 0 {
		return id, nil
	}
	data, status, err := syncHTTP(opts, http.MethodGet, "/api/v1/games", nil, "")
	if err != nil {
		return 0, err
	}
	if status != http.StatusOK {
		return 0, syncAPIError(data, status, "读取游戏列表失败")
	}
	var payload struct {
		Games []struct {
			ID   int64  `json:"id"`
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"games"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return 0, err
	}
	for _, g := range payload.Games {
		if strings.EqualFold(g.Key, want) {
			return g.ID, nil
		}
	}
	return 0, fmt.Errorf("game not found: %s", want)
}

func syncReadLocalSaves(dir string) (map[string]syncLocalSave, error) {
	out := map[string]syncLocalSave{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		name := filepath.ToSlash(rel)
		if !savepath.ValidSaveName(name) {
			fmt.Fprintf(os.Stderr, "warning: skipping invalid save name %q\n", name)
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[name] = syncLocalSave{Name: name, Path: p, Data: data, SHA256: hex.EncodeToString(sum[:])}
		return nil
	})
	return out, err
}

type syncSummary struct {
	uploaded   int
	downloaded int
	unchanged  int
	conflicts  int
	errors     int
}

func runSaveSync(opts syncCLIOptions, gameID int64) (syncSummary, error) {
	var res syncSummary
	local, err := syncReadLocalSaves(opts.dir)
	if err != nil {
		return res, err
	}
	basePath := fmt.Sprintf("/api/v1/games/%d/saves", gameID)
	data, status, err := syncHTTP(opts, http.MethodGet, basePath, nil, "")
	if err != nil {
		return res, err
	}
	if status != http.StatusOK {
		return res, syncAPIError(data, status, "读取云端存档失败")
	}
	var list struct {
		Saves []syncRemoteSave `json:"saves"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return res, err
	}
	remote := map[string]syncRemoteSave{}
	for _, m := range list.Saves {
		remote[m.Name] = m
	}
	namesSet := map[string]bool{}
	for name := range local {
		namesSet[name] = true
	}
	for name := range remote {
		namesSet[name] = true
	}
	names := make([]string, 0, len(namesSet))
	for name := range namesSet {
		names = append(names, name)
	}
	sort.Strings(names)

	uploadFile := func(name string, baseVersion int64) {
		l := local[name]
		if opts.dryRun {
			fmt.Printf("upload   %s (base v%d, %d bytes)\n", name, baseVersion, len(l.Data))
			res.uploaded++
			return
		}
		endpoint := basePath + "/file?name=" + url.QueryEscape(name) + "&base_version=" + strconv.FormatInt(baseVersion, 10)
		data, status, err := syncHTTP(opts, http.MethodPut, endpoint, strings.NewReader(string(l.Data)), "application/octet-stream")
		if err != nil {
			fmt.Fprintf(os.Stderr, "upload failed %s: %v\n", name, err)
			res.errors++
			return
		}
		if status == http.StatusConflict {
			fmt.Printf("conflict %s: cloud version changed during sync\n", name)
			res.conflicts++
			return
		}
		if status != http.StatusOK {
			fmt.Fprintf(os.Stderr, "upload failed %s: %v\n", name, syncAPIError(data, status, "上传失败"))
			res.errors++
			return
		}
		fmt.Printf("uploaded %s (%d bytes)\n", name, len(l.Data))
		res.uploaded++
	}
	downloadFile := func(r syncRemoteSave) {
		if opts.dryRun {
			fmt.Printf("download %s (v%d, %d bytes)\n", r.Name, r.Version, r.Size)
			res.downloaded++
			return
		}
		data, status, err := syncHTTP(opts, http.MethodGet, basePath+"/"+strconv.FormatInt(r.ID, 10)+"/download", nil, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "download failed %s: %v\n", r.Name, err)
			res.errors++
			return
		}
		if status != http.StatusOK {
			fmt.Fprintf(os.Stderr, "download failed %s: %v\n", r.Name, syncAPIError(data, status, "下载失败"))
			res.errors++
			return
		}
		path := filepath.Join(opts.dir, filepath.FromSlash(r.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "download failed %s: %v\n", r.Name, err)
			res.errors++
			return
		}
		tmp := path + ".rmo-sync.tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "download failed %s: %v\n", r.Name, err)
			res.errors++
			return
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			fmt.Fprintf(os.Stderr, "download failed %s: %v\n", r.Name, err)
			res.errors++
			return
		}
		fmt.Printf("downloaded %s (%d bytes)\n", r.Name, len(data))
		res.downloaded++
	}

	for _, name := range names {
		l, hasLocal := local[name]
		r, hasRemote := remote[name]
		remoteActive := hasRemote && !r.Deleted
		switch {
		case hasLocal && remoteActive:
			if l.SHA256 == r.SHA256 {
				res.unchanged++
				continue
			}
			switch {
			case opts.mode == "pull":
				downloadFile(r)
			case opts.mode == "push":
				if opts.prefer == "remote" {
					downloadFile(r)
				} else {
					uploadFile(name, r.Version)
				}
			case opts.prefer == "local":
				uploadFile(name, r.Version)
			case opts.prefer == "remote":
				downloadFile(r)
			default:
				fmt.Printf("conflict  %s: local and cloud differ (use -prefer local|remote)\n", name)
				res.conflicts++
			}
		case hasLocal && hasRemote && r.Deleted:
			if opts.mode == "pull" {
				if opts.prefer == "remote" && !opts.dryRun {
					_ = os.Remove(l.Path)
					fmt.Printf("removed   %s (deleted in cloud)\n", name)
					res.downloaded++
				} else if opts.prefer != "remote" {
					fmt.Printf("conflict  %s: deleted in cloud but exists locally (use -prefer local|remote)\n", name)
					res.conflicts++
				}
				continue
			}
			if opts.mode == "push" || opts.prefer == "local" {
				uploadFile(name, r.Version)
			} else if opts.prefer == "remote" {
				if !opts.dryRun {
					_ = os.Remove(l.Path)
				}
				fmt.Printf("removed   %s (deleted in cloud)\n", name)
				res.downloaded++
			} else {
				fmt.Printf("conflict  %s: deleted in cloud but exists locally (use -prefer local|remote)\n", name)
				res.conflicts++
			}
		case hasLocal:
			if opts.mode == "pull" {
				res.unchanged++
				continue
			}
			base := int64(0)
			if hasRemote {
				base = r.Version
			}
			uploadFile(name, base)
		case remoteActive:
			if opts.mode == "push" {
				res.unchanged++
				continue
			}
			downloadFile(r)
		}
	}
	fmt.Printf("sync complete: %d uploaded, %d downloaded, %d unchanged, %d conflicts, %d errors\n",
		res.uploaded, res.downloaded, res.unchanged, res.conflicts, res.errors)
	return res, nil
}

var _ = errors.New
