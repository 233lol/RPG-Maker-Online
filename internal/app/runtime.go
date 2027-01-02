package app

import (
	"compress/gzip"
	"errors"
	"io"
	"log"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (a *App) handleRuntimeAPI(w http.ResponseWriter, r *http.Request, g Game) {
	w.Header().Set("Cache-Control", "no-store")
	rest := strings.TrimPrefix(r.URL.Path, "/_rmo/api/")
	if rest == "events" && r.Method == http.MethodPost {
		if !sameOrigin(r) {
			writeError(w, 403, "跨站请求被拒绝")
			return
		}
		u, ok := a.runtimeUser(w, r, g, false)
		if !ok {
			return
		}
		type eventPayload struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		}
		var req struct {
			Level   string         `json:"level"`
			Message string         `json:"message"`
			Events  []eventPayload `json:"events"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "bad json")
			return
		}
		events := req.Events
		if req.Message != "" || req.Level != "" {
			events = append(events, eventPayload{Level: req.Level, Message: req.Message})
		}
		if len(events) == 0 {
			writeError(w, 400, "bad json")
			return
		}
		if len(events) > 50 {
			events = events[:50]
		}
		added := 0
		for _, ev := range events {
			if ev.Level != "error" && ev.Level != "warn" && ev.Level != "info" {
				ev.Level = "error"
			}
			msg := strings.TrimSpace(ev.Message)
			if msg == "" {
				continue
			}
			if utf8.RuneCountInString(msg) > 1500 {
				msg = string([]rune(msg)[:1500])
			}
			a.store.AddEvent(g.ID, &u.ID, ev.Level, msg)
			added++
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": added})
		return
	}

	if rest == "heartbeat" && r.Method == http.MethodPost {
		if !sameOrigin(r) {
			writeError(w, 403, "跨站请求被拒绝")
			return
		}
		tok, err := r.Cookie(runtimeCookie)
		if err != nil || tok.Value == "" {
			writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
			return
		}
		if !gameAvailableNow(g, now()) {
			_ = a.store.DeleteRuntimeSession(sha256hex(tok.Value), g.ID)
			a.runtimeAvailabilityBlockedAPI(w, g)
			return
		}
		var req struct {
			HiddenSeconds int64 `json:"hidden_seconds"`
		}
		if r.Body != nil {
			_ = readJSON(r, &req)
		}
		idle := req.HiddenSeconds
		if idle < 0 {
			idle = 0
		}
		if idle > 86400 {
			idle = 86400
		}
		added, err := a.store.RecordPlayHeartbeat(sha256hex(tok.Value), g.ID, a.cfg.RuntimeTTL(), 180, idle)
		if errors.Is(err, errNotFound) {
			writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
			return
		}
		if err != nil {
			writeError(w, 500, "记录游玩时间失败")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": added})
		return
	}

	u, ok := a.runtimeUser(w, r, g, true)
	if !ok {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		writeError(w, 403, "跨站请求被拒绝")
		return
	}
	if rest == "uploads" || strings.HasPrefix(rest, "uploads/") {
		a.handleRuntimeUploads(w, r, g, u, rest)
		return
	}
	if rest == "assets" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, 405, "method not allowed")
			return
		}
		validateRel := func(raw string) (string, bool) {
			raw = strings.TrimPrefix(strings.ReplaceAll(raw, "\\", "/"), "/")
			if strings.ContainsRune(raw, 0) {
				writeError(w, 400, "非法目录路径")
				return "", false
			}
			for _, seg := range strings.Split(raw, "/") {
				if seg == ".." {
					writeError(w, 400, "非法目录路径")
					return "", false
				}
			}
			clean := path.Clean("/" + raw)
			clean = strings.TrimPrefix(clean, "/")
			if clean == "." {
				clean = ""
			}
			if unsafePath("/" + clean) {
				writeError(w, 400, "非法目录路径")
				return "", false
			}
			for _, seg := range strings.Split(clean, "/") {
				if seg == "" {
					continue
				}
				low := strings.ToLower(seg)
				if strings.HasPrefix(seg, ".") || low == "save" || low == "_rmo" {
					writeError(w, 404, "not found")
					return "", false
				}
			}
			return clean, true
		}
		rootQuery := strings.TrimSpace(r.URL.Query().Get("root"))
		useRoot := rootQuery == "1" || strings.EqualFold(rootQuery, "true")
		assetPrefix := gameWebPrefix(g)
		if useRoot {
			assetPrefix = ""
		}
		rawQuery := strings.TrimSpace(r.URL.Query().Get("raw"))
		wantRaw := rawQuery == "1" || strings.EqualFold(rawQuery, "true")
		// Lightweight metadata lookup used by the runtime fs.exists/stat shims
		// so probing assets does not download their full content.
		if rawPath := strings.TrimSpace(r.URL.Query().Get("path")); rawPath != "" {
			clean, ok := validateRel(rawPath)
			if !ok {
				return
			}
			if clean == "" {
				writeJSON(w, 200, map[string]any{"exists": true, "dir": true, "size": 0})
				return
			}
			gfs, err := a.gameStorageFor(g)
			if err != nil {
				if isStorageUnavailable(err) {
					log.Printf("game storage unavailable for %s: %v", g.Key, err)
					writeError(w, 503, "无法访问该存储源")
					return
				}
				writeError(w, 404, "游戏目录不可用")
				return
			}
			rel := joinGameRel(assetPrefix, clean)
			if wantRaw {
				body, info, err := gfs.Open(r.Context(), rel, 0, -1)
				if err != nil {
					writeStorageError(w, r, rel, err)
					return
				}
				defer body.Close()
				h := w.Header()
				h.Set("Content-Type", "application/octet-stream")
				h.Set("Content-Length", strconv.FormatInt(info.Size, 10))
				h.Set("X-Content-Type-Options", "nosniff")
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(http.StatusOK)
				if _, copyErr := io.Copy(a.streamingGameWriter(w), body); copyErr != nil {
					log.Printf("stream runtime asset %q failed: %v", rel, copyErr)
				}
				return
			}
			if info, err := gfs.Stat(r.Context(), rel); err == nil {
				writeJSON(w, 200, map[string]any{"exists": true, "dir": false, "size": info.Size})
				return
			}
			if _, err := gfs.List(r.Context(), rel); err == nil {
				writeJSON(w, 200, map[string]any{"exists": true, "dir": true, "size": 0})
				return
			} else if isStorageUnavailable(err) {
				log.Printf("game storage unavailable for %s: %v", g.Key, err)
				writeError(w, 503, "无法访问该存储源")
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		dir := strings.TrimSpace(r.URL.Query().Get("dir"))
		clean, ok := validateRel(dir)
		if !ok {
			return
		}
		gfs, err := a.gameStorageFor(g)
		if err != nil {
			if isStorageUnavailable(err) {
				log.Printf("game storage unavailable listing assets for %s: %v", g.Key, err)
				writeError(w, 503, "无法访问该存储源")
				return
			}
			writeError(w, 404, "游戏目录不可用")
			return
		}
		dirRel := joinGameRel(assetPrefix, clean)
		entries, err := gfs.List(r.Context(), dirRel)
		if err != nil {
			if storageErrorIsNotFound(err) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if isStorageUnavailable(err) {
				log.Printf("game storage list error for %s: %v", g.Key, err)
				writeError(w, 503, "无法访问该存储源")
				return
			}
			writeError(w, 500, "读取目录失败")
			return
		}
		type assetEntry struct {
			Name string `json:"name"`
			Dir  bool   `json:"dir"`
		}
		out := make([]assetEntry, 0, len(entries))
		for _, e := range entries {
			n := e.Name
			low := strings.ToLower(n)
			if strings.HasPrefix(n, ".") || low == "save" || low == "_rmo" {
				continue
			}
			out = append(out, assetEntry{Name: n, Dir: e.IsDir})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		if len(entries) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, 200, map[string]any{"entries": out})
		return
	}
	if rest == "storage" {
		switch r.Method {
		case http.MethodGet:
			entries, err := a.store.ListStorage(u.ID, g.ID)
			if err != nil {
				writeError(w, 500, "读取插件存储失败")
				return
			}
			writeJSON(w, 200, map[string]any{"entries": entries})
		case http.MethodPost:
			var req struct {
				Changes []StorageChange `json:"changes"`
			}
			if err := readJSONLimit(r, &req, storageRequestBodyLimit(a.store.StorageLimits())); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			res, err := a.store.ApplyStorageChanges(u.ID, g.ID, req.Changes)
			if errors.Is(err, errStorageInvalid) {
				writeError(w, 400, "非法的插件存储键")
				return
			}
			if errors.Is(err, errStorageLimit) {
				writeError(w, 413, storageLimitError(a.store.StorageLimits()))
				return
			}
			if err != nil {
				writeError(w, 500, "保存插件存储失败")
				return
			}
			writeJSON(w, 200, res)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if rest == "prefs" {
		a.handleRuntimePrefs(w, r, u, g)
		return
	}
	if rest == "prefs/global" {
		a.handleGlobalRuntimePrefs(w, r, u)
		return
	}
	if rest == "files" && r.Method == http.MethodGet {
		files, err := a.store.ListSaveMetas(u.ID, g.ID)
		if err != nil {
			writeError(w, 500, "读取存档失败")
			return
		}
		writeJSON(w, 200, map[string]any{"files": files})
		return
	}
	if !strings.HasPrefix(rest, "files/") {
		writeError(w, 404, "not found")
		return
	}
	name := strings.TrimPrefix(rest, "files/")
	if !validSaveName(name) {
		writeError(w, 400, "非法存档文件名")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && a.rejectDisabledSaves(w, g) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		f, err := a.store.GetSaveFileByName(u.ID, g.ID, name)
		if err != nil || f.Deleted {
			writeError(w, 404, "存档不存在")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-RMO-Version", strconv.FormatInt(f.Version, 10))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write(f.Data)
	case http.MethodPut, http.MethodPost:
		base, ok := parseBaseVersion(r)
		if !ok {
			writeError(w, 400, "缺少或无效的 X-RMO-Base-Version")
			return
		}
		maxSave := a.gameMaxSaveBytes(g)
		var body []byte
		var readErr error
		encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("X-RMO-Encoding")))
		if encoding == "" {
			encoding = strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		}
		if encoding == "gzip" {
			gz, err := gzip.NewReader(http.MaxBytesReader(w, r.Body, maxSave+1))
			if err != nil {
				writeError(w, 400, "无效的压缩存档数据")
				return
			}
			body, readErr = io.ReadAll(io.LimitReader(gz, maxSave+1))
			_ = gz.Close()
			if readErr != nil {
				writeError(w, 400, "无效的压缩存档数据")
				return
			}
		} else {
			body, readErr = io.ReadAll(http.MaxBytesReader(w, r.Body, maxSave+1))
			if readErr != nil {
				writeError(w, 413, "存档文件超过大小限制")
				return
			}
		}
		if int64(len(body)) > maxSave {
			writeError(w, 413, "存档文件超过大小限制")
			return
		}
		if !a.checkDiskSpace(w, a.cfg.DataDir, int64(len(body))) {
			return
		}
		reason := r.Header.Get("X-RMO-Reason")
		if reason == "" {
			reason = "game"
		}
		meta, err := a.store.PutSaveFile(u.ID, g.ID, name, body, sha256bytes(body), base, reason, a.gameHistoryKeep(g))
		if errors.Is(err, errConflict) {
			cur, del, _ := a.store.CurrentSaveVersion(u.ID, g.ID, name)
			writeJSON(w, 409, map[string]any{"error": "conflict", "code": "SAVE_CONFLICT", "version": cur, "deleted": del})
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法保存该存档，请联系管理员调整配额")
			return
		}
		if err != nil {
			writeError(w, 500, "保存失败")
			return
		}
		writeJSON(w, 200, meta)
	case http.MethodDelete:
		base, ok := parseBaseVersion(r)
		if !ok {
			writeError(w, 400, "缺少或无效的 X-RMO-Base-Version")
			return
		}
		meta, err := a.store.DeleteSaveFile(u.ID, g.ID, name, base)
		if errors.Is(err, errConflict) {
			cur, del, _ := a.store.CurrentSaveVersion(u.ID, g.ID, name)
			writeJSON(w, 409, map[string]any{"error": "conflict", "code": "SAVE_CONFLICT", "version": cur, "deleted": del})
			return
		}
		if err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		writeJSON(w, 200, meta)
	default:
		writeError(w, 405, "method not allowed")
	}
}

func parseBaseVersion(r *http.Request) (int64, bool) {
	s := strings.TrimSpace(r.Header.Get("X-RMO-Base-Version"))
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
