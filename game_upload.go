package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// maxArchiveUploadBytes caps the compressed archive size accepted from the
// admin web upload; the archive is converted into a .rmopk in packDir.
const maxArchiveUploadBytes int64 = 4 << 30

var archiveUploadExts = []string{".zip", ".7z", ".tar", ".tar.gz", ".tgz", ".tar.zst", ".tzst", ".tar.bz2", ".tbz2"}

func archiveUploadExt(filename string) string {
	low := strings.ToLower(strings.TrimSpace(filename))
	for _, ext := range archiveUploadExts {
		if strings.HasSuffix(low, ext) {
			return ext
		}
	}
	return ""
}

func (a *App) handleAdminUploadGameArchive(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxArchiveUploadBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	tmpDir, err := os.MkdirTemp("", "rmo-upload-*")
	if err != nil {
		writeError(w, 500, "创建上传临时目录失败")
		return
	}
	defer os.RemoveAll(tmpDir)

	var tmpPath, filename string
	var written int64
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeError(w, 413, "上传文件过大")
			} else {
				writeError(w, 400, "读取上传文件失败")
			}
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		filename = filepath.Base(strings.TrimSpace(part.FileName()))
		ext := archiveUploadExt(filename)
		if ext == "" {
			part.Close()
			writeError(w, 400, "仅支持上传 zip、7z、tar 等游戏压缩包")
			return
		}
		tmpPath = filepath.Join(tmpDir, "upload"+ext)
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			part.Close()
			writeError(w, 500, "创建上传文件失败")
			return
		}
		n, copyErr := io.Copy(f, io.LimitReader(part, maxArchiveUploadBytes+1))
		closeErr := f.Close()
		part.Close()
		written = n
		if copyErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(copyErr, &maxErr) {
				writeError(w, 413, "上传文件过大")
			} else {
				writeError(w, 400, "读取上传文件失败")
			}
			return
		}
		if n > maxArchiveUploadBytes {
			writeError(w, 413, "上传文件过大")
			return
		}
		if closeErr != nil {
			writeError(w, 500, "写入上传文件失败")
			return
		}
		break
	}
	if tmpPath == "" {
		writeError(w, 400, "请选择要上传的压缩包")
		return
	}

	var outPath string
	for i := 0; i < 8; i++ {
		cand := filepath.Join(a.cfg.packDir(), randomGameKey()+".rmopk")
		if _, err := os.Stat(cand); err == nil {
			continue
		}
		if _, err := a.store.GetGameByRoot(cand); err == nil {
			continue
		}
		outPath = cand
		break
	}
	if outPath == "" {
		writeError(w, 500, "无法分配压缩包路径")
		return
	}
	res, err := PackToFile(r.Context(), tmpPath, outPath, packBuildOptions{Write: packWriteOptions{Compress: "auto"}})
	if err != nil {
		_ = os.Remove(outPath)
		if errors.Is(err, errPackNoGame) {
			writeError(w, 400, "上传的压缩包中未检测到 RPG Maker MV / MZ 游戏")
			return
		}
		log.Printf("upload archive %q failed: %v", filename, err)
		writeError(w, 400, "压缩包转换失败："+truncateUTF8(err.Error(), 200))
		return
	}
	g, _, err := a.RegisterGame(outPath)
	if err != nil {
		_ = os.Remove(outPath)
		writeError(w, 500, "登记游戏失败")
		return
	}
	a.audit(r, &admin, "", "game_upload_archive",
		fmt.Sprintf("%s：上传 %s（%d 字节，%d 个文件）创建压缩包游戏", g.Name, filename, written, res.Files))
	writeJSON(w, 201, map[string]any{"game": g})
}
