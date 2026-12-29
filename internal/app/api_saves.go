package app

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

func (a *App) handleSaves(w http.ResponseWriter, r *http.Request, gameID int64, parts []string) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	game, ok := a.gameAccess(w, r, u, gameID)
	if !ok {
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && a.rejectDisabledSaves(w, game) {
		return
	}

	// /saves
	if len(parts) == 0 || parts[0] == "" {
		switch r.Method {
		case http.MethodGet:
			saves, err := a.store.ListSaveMetas(u.ID, gameID)
			if err != nil {
				writeError(w, 500, "读取存档失败")
				return
			}
			writeJSON(w, 200, map[string]any{"saves": a.enrichSaveMetas(u.ID, game, saves), "max_save_bytes": a.gameMaxSaveBytes(game)})
		case http.MethodPost:
			a.importSaves(w, r, u, game, gameID)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if parts[0] == "file" && (r.Method == http.MethodPut || r.Method == http.MethodPost) {
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if !validSaveName(name) {
			writeError(w, 400, "非法存档文件名")
			return
		}
		baseVersion, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("base_version")), 10, 64)
		if baseVersion < 0 {
			baseVersion = 0
		}
		maxSave := a.gameMaxSaveBytes(game)
		if !a.checkDiskSpace(w, a.cfg.DataDir, requestContentLengthNeed(r)) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxSave+1)
		data, err := io.ReadAll(io.LimitReader(r.Body, maxSave+1))
		if err != nil {
			writeError(w, 400, "读取存档内容失败")
			return
		}
		if int64(len(data)) > maxSave {
			writeError(w, 413, "存档过大")
			return
		}
		meta, err := a.store.PutSaveFile(u.ID, gameID, name, data, sha256bytes(data), baseVersion, "import", a.gameHistoryKeep(game))
		if errors.Is(err, errConflict) {
			writeError(w, 409, "存档版本已变化，请刷新后重试")
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额")
			return
		}
		if err != nil {
			writeError(w, 500, "保存存档失败")
			return
		}
		a.audit(r, &u, "", "save_sync_upload", game.Name+" / "+name)
		writeJSON(w, 200, map[string]any{"save": meta})
		return
	}
	if parts[0] == "export" && r.Method == http.MethodGet {
		a.exportSaves(w, r, u, gameID)
		return
	}
	if parts[0] == "export" && r.Method == http.MethodGet {
		a.exportSaves(w, r, u, gameID)
		return
	}
	if parts[0] == "batch-delete" && r.Method == http.MethodPost {
		a.handleSavesBatchDelete(w, r, u, gameID)
		return
	}
	sid, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的存档 ID")
		return
	}
	f, err := a.store.GetSaveFileByID(sid, u.ID, gameID)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "存档不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取存档失败")
		return
	}
	if len(parts) == 1 {
		if r.Method == http.MethodDelete {
			meta, err := a.store.DeleteSaveFile(u.ID, gameID, f.Name, f.Version)
			if errors.Is(err, errConflict) {
				writeError(w, 409, "存档版本已变化，请刷新后重试")
				return
			}
			if err != nil {
				writeError(w, 500, "删除失败")
				return
			}
			a.audit(r, &u, "", "save_delete", game.Name+" / "+f.Name)
			writeJSON(w, 200, map[string]any{"save": meta})
			return
		}
		writeError(w, 405, "method not allowed")
		return
	}
	switch {
	case parts[1] == "diff" && len(parts) == 2 && r.Method == http.MethodGet:
		a.saveRevisionDiff(w, r, u, game, gameID, f)
	case parts[1] == "download" && r.Method == http.MethodGet:
		a.sendSaveDownload(w, r, f.Name, f.Data, f.SHA256, f.UpdatedAt)
	case parts[1] == "inspect" && len(parts) == 2 && r.Method == http.MethodGet:
		a.handleSaveInspect(w, r, u, game, f)
	case parts[1] == "edit" && len(parts) == 2 && (r.Method == http.MethodPost || r.Method == http.MethodPatch):
		a.handleSaveEdit(w, r, u, game, f)
	case parts[1] == "revisions" && len(parts) == 2 && r.Method == http.MethodGet:
		revs, err := a.store.ListRevisions(f.ID)
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		writeJSON(w, 200, map[string]any{"revisions": revs, "file": map[string]any{"id": f.ID, "name": f.Name, "version": f.Version, "deleted": f.Deleted}})
	case parts[1] == "restore" && r.Method == http.MethodPost:
		var req struct {
			Version int64 `json:"version"`
		}
		if err := readJSON(r, &req); err != nil || req.Version <= 0 {
			writeError(w, 400, "请求格式错误")
			return
		}
		rev, err := a.store.GetRevision(f.ID, req.Version)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "历史版本不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		if !a.checkDiskSpace(w, a.cfg.DataDir, int64(len(rev.Data))) {
			return
		}
		meta, err := a.store.ManagerPutSave(u.ID, gameID, f.Name, rev.Data, rev.SHA256, "restore", a.gameHistoryKeep(game))
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法恢复该版本")
			return
		}
		if err != nil {
			writeError(w, 500, "恢复失败")
			return
		}
		a.audit(r, &u, "", "save_restore", fmt.Sprintf("%s / %s → v%d", game.Name, f.Name, req.Version))
		writeJSON(w, 200, map[string]any{"save": meta})
	case len(parts) == 4 && parts[1] == "revisions" && parts[3] == "download" && r.Method == http.MethodGet:
		ver, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			writeError(w, 400, "无效版本号")
			return
		}
		rev, err := a.store.GetRevision(f.ID, ver)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "历史版本不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		a.sendSaveDownload(w, r, f.Name, rev.Data, rev.SHA256, rev.CreatedAt)
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) sendSaveDownload(w http.ResponseWriter, r *http.Request, name string, data []byte, sha string, ts int64) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeASCIIFilename(name)))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func safeASCIIFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' && r != ';' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "save.bin"
	}
	return b.String()
}

func (a *App) importSaves(w http.ResponseWriter, r *http.Request, u User, game Game, gameID int64) {
	if a.gameSavesDisabled(game) {
		writeError(w, 403, "该游戏已禁用存档")
		return
	}
	maxSave := a.gameMaxSaveBytes(game)
	if !a.checkDiskSpace(w, a.cfg.DataDir, requestContentLengthNeed(r)) {
		return
	}
	maxTotal := maxSave * 20
	// Cap uploads at 128 MiB by default (while always allowing at least one
	// max-size save). Zip uploads are spooled to a temp file and imported one
	// entry at a time so peak memory stays bounded by a single save file.
	const maxImportTotalBytes int64 = 128 << 20
	if maxTotal > maxImportTotalBytes {
		maxTotal = maxImportTotalBytes
	}
	if maxTotal < maxSave {
		maxTotal = maxSave
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "请使用 multipart/form-data 上传存档")
		return
	}
	type imported struct {
		Name string `json:"name"`
	}
	done := []imported{}
	skipped := []string{}
	writeImportErr := func(name string, err error) bool {
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法导入："+name)
		} else {
			writeError(w, 500, "保存失败："+name)
		}
		return false
	}
	for count := 0; count < 200; count++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, 413, "上传内容过大或格式错误")
			return
		}
		rawName := part.FileName()
		if rawName == "" {
			part.Close()
			continue
		}
		rawName = strings.ReplaceAll(rawName, "\\", "/")
		base := filepath.Base(rawName)
		isZip := strings.HasSuffix(strings.ToLower(base), ".zip")
		if isZip {
			zipSkipped, status, msg := importZipFromReader(part, maxSave, maxTotal, func(name string, data []byte) error {
				if _, err := a.store.ManagerPutSave(u.ID, gameID, name, data, sha256bytes(data), "import", a.gameHistoryKeep(game)); err != nil {
					return err
				}
				done = append(done, imported{Name: name})
				return nil
			})
			part.Close()
			if status != 0 {
				writeError(w, status, msg)
				return
			}
			skipped = append(skipped, zipSkipped...)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, maxSave+1))
		part.Close()
		if err != nil {
			writeError(w, 400, "读取上传内容失败")
			return
		}
		if int64(len(data)) > maxSave {
			writeError(w, 413, "存档文件过大："+base)
			return
		}
		if !validSaveName(base) {
			writeError(w, 400, "非法存档文件名："+base)
			return
		}
		if _, err := a.store.ManagerPutSave(u.ID, gameID, base, data, sha256bytes(data), "import", a.gameHistoryKeep(game)); err != nil {
			writeImportErr(base, err)
			return
		}
		done = append(done, imported{Name: base})
	}
	if len(done) == 0 {
		writeError(w, 400, "没有收到存档文件")
		return
	}
	a.audit(r, &u, "", "save_import", fmt.Sprintf("游戏 #%d：导入 %d 个文件", gameID, len(done)))
	writeJSON(w, 200, map[string]any{"imported": done, "skipped": skipped})
}

type zipSaveEntry struct {
	Name string
	Data []byte
}

// importZipFromReader spools a zip upload to a temporary file, validates its
// entry list, then decompresses and imports one entry at a time.
func importZipFromReader(reader io.Reader, maxFile, maxTotal int64, put func(name string, data []byte) error) (skipped []string, status int, msg string) {
	tmp, err := os.CreateTemp("", "rmo-import-*.zip")
	if err != nil {
		return nil, 500, "创建临时文件失败"
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	written, copyErr := io.Copy(tmp, io.LimitReader(reader, maxTotal+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		return nil, 400, "读取上传内容失败"
	}
	if written > maxTotal {
		return nil, 413, "上传内容超过大小限制"
	}
	if closeErr != nil {
		return nil, 500, "写入临时文件失败"
	}
	zf, err := os.Open(tmpPath)
	if err != nil {
		return nil, 500, "读取上传内容失败"
	}
	defer zf.Close()
	st, err := zf.Stat()
	if err != nil {
		return nil, 500, "读取上传内容失败"
	}
	var putErr error
	var putErrName string
	skipped, err = walkSaveZip(zf, st.Size(), maxFile, maxTotal, func(e zipSaveEntry) error {
		if err := put(e.Name, e.Data); err != nil {
			putErr = err
			putErrName = e.Name
			return err
		}
		return nil
	})
	if putErr != nil {
		if errors.Is(putErr, errQuotaExceeded) {
			return nil, 413, "超出账号存储配额，无法导入：" + putErrName
		}
		return nil, 500, "保存失败：" + putErrName
	}
	if err != nil {
		return nil, 400, err.Error()
	}
	return skipped, 0, ""
}

// walkSaveZip validates every entry before importing the accepted files one at
// a time via fn. It enforces per-file/total uncompressed limits to guard
// against zip bombs while keeping only one decompressed file in memory.
func walkSaveZip(r io.ReaderAt, size, maxFile, maxTotal int64, fn func(zipSaveEntry) error) ([]string, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, errors.New("无法读取 zip 压缩包")
	}
	type pendingEntry struct {
		file *zip.File
		base string
	}
	accepted := []pendingEntry{}
	skipped := []string{}
	seen := map[string]bool{}
	var declaredTotal int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		raw := strings.ReplaceAll(f.Name, "\\", "/")
		clean := path.Clean(strings.TrimPrefix(raw, "./"))
		valid := clean != "" && clean != "." && clean != ".." && !strings.HasPrefix(clean, "/") && !strings.HasPrefix(clean, "../")
		if valid {
			for _, seg := range strings.Split(clean, "/") {
				if seg == "" || strings.HasPrefix(seg, ".") {
					valid = false
					break
				}
			}
		}
		if strings.Contains(raw, "__MACOSX/") || !valid || !validSaveName(clean) {
			skipped = append(skipped, raw)
			continue
		}
		name := clean
		base := name
		if f.UncompressedSize64 > uint64(maxFile) {
			return nil, errors.New("压缩包中的文件过大：" + base)
		}
		if int64(f.UncompressedSize64) > maxTotal-declaredTotal {
			return nil, errors.New("压缩包解压后超过大小限制")
		}
		declaredTotal += int64(f.UncompressedSize64)
		if seen[name] {
			skipped = append(skipped, raw)
			continue
		}
		if len(accepted) >= 200 {
			return nil, errors.New("压缩包中的存档文件过多（最多 200 个）")
		}
		seen[name] = true
		accepted = append(accepted, pendingEntry{file: f, base: name})
	}
	var total int64
	for _, p := range accepted {
		rc, err := p.file.Open()
		if err != nil {
			return nil, errors.New("解压失败：" + p.base)
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxFile+1))
		rc.Close()
		if err != nil {
			return nil, errors.New("解压失败：" + p.base)
		}
		if int64(len(b)) > maxFile {
			return nil, errors.New("压缩包中的文件过大：" + p.base)
		}
		total += int64(len(b))
		if total > maxTotal {
			return nil, errors.New("压缩包解压后超过大小限制")
		}
		if err := fn(zipSaveEntry{Name: p.base, Data: b}); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

// readSaveZip extracts engine save files from a zip archive. It is kept as a
// small helper around walkSaveZip for callers/tests that want all entries.
func readSaveZip(data []byte, maxFile, maxTotal int64) ([]zipSaveEntry, []string, error) {
	out := []zipSaveEntry{}
	skipped, err := walkSaveZip(bytes.NewReader(data), int64(len(data)), maxFile, maxTotal, func(e zipSaveEntry) error {
		out = append(out, e)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return out, skipped, nil
}

func (a *App) exportSaves(w http.ResponseWriter, r *http.Request, u User, gameID int64) {
	ids, ok := parseIDList(r.URL.Query().Get("ids"))
	if !ok {
		writeError(w, 400, "无效的存档 ID 列表")
		return
	}
	n, err := a.writeSelectedSavesZip(w, r, u.ID, gameID, ids)
	if err != nil {
		writeError(w, 500, "读取存档失败")
		return
	}
	a.audit(r, &u, "", "save_export", fmt.Sprintf("游戏 #%d：导出 %d 个存档文件", gameID, n))
}
