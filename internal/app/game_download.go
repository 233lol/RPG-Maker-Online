package app

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
)

// storedZipExts lists extensions whose content is already compressed or
// encrypted, so deflating them again wastes CPU and rarely shrinks the output.
var storedZipExts = map[string]struct{}{
	".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".webp": {}, ".avif": {}, ".ico": {},
	".rpgmvp": {}, ".rpgmvo": {}, ".rpgmvm": {}, ".png_": {}, ".ogg_": {}, ".m4a_": {}, ".webp_": {},
	".mp3": {}, ".ogg": {}, ".oga": {}, ".m4a": {}, ".aac": {}, ".opus": {}, ".flac": {},
	".mp4": {}, ".m4v": {}, ".webm": {}, ".mov": {}, ".mkv": {},
	".zip": {}, ".7z": {}, ".rar": {}, ".gz": {}, ".tgz": {}, ".bz2": {}, ".xz": {}, ".zst": {}, ".br": {},
	".woff": {}, ".woff2": {},
}

func zipMethodForName(name string) uint16 {
	if _, ok := storedZipExts[strings.ToLower(path.Ext(name))]; ok {
		return zip.Store
	}
	return zip.Deflate
}

// handleAdminDownloadGame streams a game either as a standard runtime-file zip
// archive or repacked into the custom .rmopk package format with caller-chosen
// compression options. Source files are only read and never modified.
func (a *App) handleAdminDownloadGame(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, 405, "method not allowed")
		return
	}
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "zip"
	}
	if format != "zip" && format != "rmopk" && format != "pack" {
		writeError(w, 400, "不支持的下载格式（可用 zip / rmopk）")
		return
	}
	if rawArchiveRequested(r) {
		a.streamGameRawArchiveDownload(w, r, g, admin)
		return
	}
	switch format {
	case "zip":
		a.streamGameZipDownload(w, r, g, admin)
	case "rmopk", "pack":
		a.streamGamePackDownload(w, r, g, admin)
	}
}

func rawArchiveRequested(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("raw"))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// archiveSourceForGame resolves the underlying archive file for an
// archive-stored game (.rmopk / .tar / .zip / .7z) so it can be streamed
// directly without re-packing.
func (a *App) archiveSourceForGame(g Game) (packSource, error) {
	if !isArchiveStorageKind(g.StorageKind) {
		return nil, fmt.Errorf("游戏不是压缩包/归档存储，无法直接下载原始文件")
	}
	root := strings.TrimSpace(g.RootPath)
	if root == "" {
		return nil, errGameFileNotFound
	}
	if isPackRootPath(root) {
		bucket, key, ok := parseS3Ref(root)
		if !ok || key == "" {
			return nil, errGameFileNotFound
		}
		target, err := a.resolveS3Target(g.BackendID)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(bucket, target.bucket) {
			return nil, errStorageUnavailable
		}
		return newS3PackSource(target.svc, bucket, key), nil
	}
	if isSMBRootPath(root) {
		refID, rel, ok := parseSMBRef(root)
		if !ok || rel == "" {
			return nil, errGameFileNotFound
		}
		if g.BackendID > 0 && g.BackendID != refID {
			return nil, errStorageUnavailable
		}
		target, err := a.resolveSMBTarget(refID)
		if err != nil {
			return nil, err
		}
		return newSMBPackSource(target.svc, rel), nil
	}
	if isRemoteRootPath(root) {
		return a.openRemotePackSource(root, g.BackendID)
	}
	st, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errGameFileNotFound
		}
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	if !st.Mode().IsRegular() {
		return nil, errGameFileNotFound
	}
	return newLocalPackSource(root), nil
}

func (a *App) streamGameRawArchiveDownload(w http.ResponseWriter, r *http.Request, g Game, admin User) {
	src, err := a.archiveSourceForGame(g)
	if err != nil {
		if isStorageUnavailable(err) || errors.Is(err, errGameFileNotFound) || errors.Is(err, errStorageBackendNotFound) || errors.Is(err, errStorageBackendDisabled) {
			a.writeGameDownloadError(w, err)
		} else {
			writeError(w, 400, err.Error())
		}
		return
	}
	ctx := r.Context()
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		a.writeGameDownloadError(w, err)
		return
	}
	body, err := src.OpenRange(ctx, 0, -1)
	if err != nil {
		a.writeGameDownloadError(w, err)
		return
	}
	defer body.Close()
	ext := archiveStorageExt(g.StorageKind)
	filename := g.Key + ext
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.WriteHeader(200)
		return
	}
	writer := a.streamingGameWriter(w)
	w.WriteHeader(200)
	if _, err := io.Copy(writer, body); err != nil {
		log.Printf("raw game archive download stream failed for %s: %v", g.Key, err)
		return
	}
	a.audit(r, &admin, "", "game_download", fmt.Sprintf("%s（原始 %s）", g.Name, ext))
}

func (a *App) writeGameDownloadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errObjectStorageNotConfigured), errors.Is(err, errStorageBackendNotFound),
		errors.Is(err, errStorageBackendDisabled):
		a.writeBackendResolveError(w, err)
	case isStorageUnavailable(err):
		log.Printf("game download storage error: %v", err)
		writeError(w, 503, "无法访问该存储源")
	case storageErrorIsNotFound(err):
		writeError(w, 404, "游戏文件不存在")
	default:
		writeError(w, 409, err.Error())
	}
}

func (a *App) streamGameZipDownload(w http.ResponseWriter, r *http.Request, g Game, admin User) {
	ctx := r.Context()
	if normalizeStorageKind(g.StorageKind) == storageKindLocal() && !dirExists(g.RootPath) {
		writeError(w, 503, "无法访问该存储源")
		return
	}
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		a.writeGameDownloadError(w, err)
		return
	}
	files, err := collectPackFSFiles(ctx, gfs)
	if err != nil {
		a.writeGameDownloadError(w, err)
		return
	}
	if len(files) == 0 {
		writeError(w, 409, "游戏目录中没有可下载的运行文件")
		return
	}
	filename := g.Key + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.WriteHeader(200)
		return
	}
	writer := a.streamingGameWriter(w)
	zw := zip.NewWriter(writer)
	failErr := false
	for _, f := range files {
		if ctx.Err() != nil {
			log.Printf("game zip download canceled for %s: %v", g.Key, ctx.Err())
			failErr = true
			break
		}
		info, err := gfs.Stat(ctx, f.rel)
		if err != nil {
			log.Printf("game zip download stat %s failed for %s: %v", f.rel, g.Key, err)
			failErr = true
			break
		}
		rc, _, err := gfs.Open(ctx, f.rel, 0, -1)
		if err != nil {
			log.Printf("game zip download open %s failed for %s: %v", f.rel, g.Key, err)
			failErr = true
			break
		}
		hdr := &zip.FileHeader{Name: f.name, Method: zipMethodForName(f.name)}
		hdr.Modified = info.ModTime
		hdr.SetMode(0o644)
		dst, err := zw.CreateHeader(hdr)
		if err == nil {
			_, err = io.Copy(dst, rc)
		}
		closeErr := rc.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			log.Printf("game zip download copy %s failed for %s: %v", f.rel, g.Key, err)
			failErr = true
			break
		}
	}
	if err := zw.Close(); err != nil {
		log.Printf("game zip download close failed for %s: %v", g.Key, err)
		failErr = true
	}
	if !failErr {
		a.audit(r, &admin, "", "game_download", fmt.Sprintf("%s（ZIP，%d 个文件）", g.Name, len(files)))
	}
}

func (a *App) streamGamePackDownload(w http.ResponseWriter, r *http.Request, g Game, admin User) {
	q := r.URL.Query()
	compress := normalizePackCompress(q.Get("compress"))
	if compress == "" {
		writeError(w, 400, "不支持的压缩模式（可用 auto / none / all）")
		return
	}
	chunkKB, err := parseOptionalQueryInt(q.Get("chunk_kb"))
	if err != nil || chunkKB < 0 || chunkKB > 4096 || (chunkKB > 0 && chunkKB < 16) {
		writeError(w, 400, "分块大小无效（0 表示自动，或 16–4096 KiB）")
		return
	}
	level, err := parseOptionalQueryInt(q.Get("level"))
	if err != nil || level < 0 || level > 22 {
		writeError(w, 400, "压缩级别无效（0 表示默认，或 1–22）")
		return
	}
	dictLevel, err := parseOptionalQueryInt(q.Get("dict_level"))
	if err != nil || dictLevel < 0 || dictLevel > 22 {
		writeError(w, 400, "字典训练级别无效（0 表示最快默认，或 1–22）")
		return
	}
	maxCompressMB, err := parseOptionalQueryInt(q.Get("max_compress_mb"))
	if err != nil || maxCompressMB < 0 || maxCompressMB > maxPackCompressMB {
		writeError(w, 400, "最大压缩文件大小无效（0 表示默认，或 1–65536 MiB）")
		return
	}
	// HEAD only reports download metadata. Building the pack here would waste
	// the full repack effort and temporary disk space for a request with no
	// body; Content-Length is omitted because the packed size is only known
	// after conversion.
	if r.Method == http.MethodHead {
		kind := normalizeStorageKind(g.StorageKind)
		if kind == storageKindLocal() {
			if !dirExists(g.RootPath) {
				writeError(w, 503, "无法访问该存储源")
				return
			}
		} else if _, fsErr := a.gameStorageFor(g); fsErr != nil {
			a.writeGameDownloadError(w, fsErr)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.rmopk"`, g.Key))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(200)
		return
	}
	if err := os.MkdirAll(a.cfg.PackDirectory(), 0o755); err != nil {
		writeError(w, 500, "创建下载临时目录失败")
		return
	}
	if err := a.ensureDiskSpaceAt(a.cfg.PackDirectory(), 0); err != nil {
		writeError(w, 507, "服务器磁盘空间不足，请清理空间后重试")
		return
	}
	tmp, err := os.CreateTemp(a.cfg.PackDirectory(), ".rmo-download-*.rmopk")
	if err != nil {
		writeError(w, 500, "创建下载临时文件失败")
		return
	}
	tmpPath := tmp.Name()
	if closeErr := tmp.Close(); closeErr != nil {
		_ = os.Remove(tmpPath)
		writeError(w, 500, "创建下载临时文件失败")
		return
	}
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.LongOperationTimeout())
	defer cancel()
	kind := normalizeStorageKind(g.StorageKind)
	opts := packBuildOptions{
		Write: packWriteOptions{
			Compress:         compress,
			ChunkSize:        int64(chunkKB) << 10,
			Level:            level,
			DictLevel:        dictLevel,
			MaxCompressBytes: resolvePackMaxCompressBytes(a.cfg, maxCompressMB),
			NoSync:           a.cfg.PackNoSync,
		},
		Force:           true,
		PrefetchWorkers: a.cfg.EffectivePackPrefetchWorkers(),
		PrefetchMaxFile: a.cfg.PackPrefetchMaxFile(),
	}
	var res packBuildResult
	if kind == storageKindLocal() && dirExists(g.RootPath) {
		res, err = PackToFile(ctx, g.RootPath, tmpPath, opts)
	} else if kind == storageKindLocal() {
		err = fmt.Errorf("游戏原目录不存在：%s", g.RootPath)
	} else {
		gfs, fsErr := a.gameStorageFor(g)
		if fsErr != nil {
			a.writeGameDownloadError(w, fsErr)
			return
		}
		res, err = PackGameFSToFile(ctx, gfs, tmpPath, opts)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeError(w, 504, "打包下载超时")
			return
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		if isStorageUnavailable(err) || errors.Is(err, errObjectStorageNotConfigured) ||
			errors.Is(err, errStorageBackendNotFound) || errors.Is(err, errStorageBackendDisabled) {
			a.writeGameDownloadError(w, err)
			return
		}
		writeError(w, 409, truncateUTF8(err.Error(), 400))
		return
	}
	if res.Files == 0 {
		writeError(w, 409, "游戏目录中没有可下载的运行文件")
		return
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		writeError(w, 500, "读取打包结果失败")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		writeError(w, 500, "读取打包结果失败")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.rmopk"`, g.Key))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writer := a.streamingGameWriter(w)
	w.WriteHeader(200)
	if _, err := io.Copy(writer, f); err != nil {
		log.Printf("game pack download stream failed for %s: %v", g.Key, err)
		return
	}
	a.audit(r, &admin, "", "game_download", fmt.Sprintf("%s（.rmopk，%d 个文件）", g.Name, res.Files))
}

func parseOptionalQueryInt(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, errors.New("invalid integer")
		}
		n = n*10 + int(r-'0')
		if n > 1<<20 {
			return 0, errors.New("integer too large")
		}
	}
	return n, nil
}
