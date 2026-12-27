package app

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	archiveUploadSessionTTL = 24 * time.Hour
	archiveUploadChunkMax   = 32 << 20
)

// ArchiveUploadSession reports the state of a resumable chunked archive upload.
type ArchiveUploadSession struct {
	ID        string `json:"id"`
	Filename  string `json:"filename"`
	Size      int64  `json:"size"`
	Received  int64  `json:"received"`
	SHA256    string `json:"sha256,omitempty"`
	StartedAt int64  `json:"started_at"`
}

type archiveUploadSession struct {
	mu      sync.Mutex
	info    ArchiveUploadSession
	tmpDir  string
	tmpPath string
}

func (s *archiveUploadSession) snapshot() ArchiveUploadSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

func (a *App) getArchiveUploadSession(id string) *archiveUploadSession {
	a.archiveUploadMu.Lock()
	session := a.archiveUploadSessions[id]
	a.archiveUploadMu.Unlock()
	return session
}

func (a *App) archiveUploadSessionPaths(id, filename string) (tmpDir, tmpPath string) {
	ext := archiveUploadExt(filename)
	dir := filepath.Join(a.archiveUploadTempRoot(), "session-"+id)
	return dir, filepath.Join(dir, "upload"+ext)
}

func (a *App) cleanupExpiredArchiveUploadSessions() {
	cutoff := now() - int64(archiveUploadSessionTTL.Seconds())
	a.archiveUploadMu.Lock()
	candidates := make(map[string]*archiveUploadSession, len(a.archiveUploadSessions))
	for id, session := range a.archiveUploadSessions {
		candidates[id] = session
	}
	a.archiveUploadMu.Unlock()
	var expired []*archiveUploadSession
	for id, session := range candidates {
		// Read the per-session timestamp without holding archiveUploadMu so a
		// concurrent cancel/drop (session.mu -> archiveUploadMu) cannot deadlock.
		if session.snapshot().StartedAt >= cutoff {
			continue
		}
		a.archiveUploadMu.Lock()
		if a.archiveUploadSessions[id] == session {
			delete(a.archiveUploadSessions, id)
			expired = append(expired, session)
		}
		a.archiveUploadMu.Unlock()
	}
	for _, session := range expired {
		info := session.snapshot()
		_ = a.store.DeleteArchiveUploadSession(info.ID)
		_ = os.RemoveAll(session.tmpDir)
	}
}

// loadPersistedArchiveUploadSessions restores resumable upload sessions saved
// in the database after a restart and drops rows whose temp files are missing
// or expired.
func (a *App) loadPersistedArchiveUploadSessions() {
	rows, err := a.store.ListArchiveUploadSessions()
	if err != nil {
		log.Printf("load archive upload sessions: %v", err)
		return
	}
	cutoff := now() - int64(archiveUploadSessionTTL.Seconds())
	restored := 0
	for _, row := range rows {
		if row.ID == "" || strings.ContainsAny(row.ID, "/\\") || row.CreatedAt < cutoff || row.Received < 0 || row.Received > row.Size {
			_ = a.store.DeleteArchiveUploadSession(row.ID)
			if dir, _ := a.archiveUploadSessionPaths(row.ID, row.Filename); row.ID != "" && !strings.ContainsAny(row.ID, "/\\") {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		tmpDir, tmpPath := a.archiveUploadSessionPaths(row.ID, row.Filename)
		st, err := os.Stat(tmpPath)
		if err != nil || !st.Mode().IsRegular() || st.Size() < row.Received {
			_ = os.RemoveAll(tmpDir)
			_ = a.store.DeleteArchiveUploadSession(row.ID)
			continue
		}
		if st.Size() > row.Received {
			// Drop any unconfirmed bytes written just before a crash.
			_ = os.Truncate(tmpPath, row.Received)
		}
		a.archiveUploadSessions[row.ID] = &archiveUploadSession{
			info: ArchiveUploadSession{
				ID:        row.ID,
				Filename:  row.Filename,
				Size:      row.Size,
				Received:  row.Received,
				SHA256:    row.SHA256,
				StartedAt: row.CreatedAt,
			},
			tmpDir:  tmpDir,
			tmpPath: tmpPath,
		}
		restored++
	}
	if restored > 0 {
		log.Printf("restored %d resumable archive upload session(s)", restored)
	}
}

func (a *App) handleInitArchiveUpload(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var req struct {
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
		SHA256   string `json:"sha256"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	filename := filepath.Base(strings.TrimSpace(req.Filename))
	ext := archiveUploadExt(filename)
	if ext == "" {
		writeError(w, 400, "仅支持上传 zip、7z、tar 等游戏压缩包")
		return
	}
	maxBytes := a.cfg.archiveUploadBytes()
	if req.Size <= 0 {
		writeError(w, 400, "无效的上传参数")
		return
	}
	if req.Size > maxBytes {
		writeError(w, 413, "上传文件过大")
		return
	}
	if !a.checkDiskSpace(w, a.cfg.DataDir, req.Size) {
		return
	}
	checksum := strings.ToLower(strings.TrimSpace(req.SHA256))
	if checksum != "" {
		if len(checksum) != 64 {
			writeError(w, 400, "无效的校验和")
			return
		}
		if _, err := hex.DecodeString(checksum); err != nil {
			writeError(w, 400, "无效的校验和")
			return
		}
	}
	tempRoot := a.archiveUploadTempRoot()
	if err := os.MkdirAll(tempRoot, 0o700); err != nil {
		writeError(w, 500, "创建上传临时目录失败")
		return
	}
	id := randomToken(16)
	tmpDir, tmpPath := a.archiveUploadSessionPaths(id, filename)
	if err := os.Mkdir(tmpDir, 0o700); err != nil {
		writeError(w, 500, "创建上传临时目录失败")
		return
	}
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		writeError(w, 500, "创建上传文件失败")
		return
	}
	_ = f.Close()
	ts := now()
	if err := a.store.CreateArchiveUploadSession(StoredArchiveUploadSession{
		ID: id, Filename: filename, Size: req.Size, Received: 0, SHA256: checksum, CreatedAt: ts, UpdatedAt: ts,
	}); err != nil {
		_ = os.RemoveAll(tmpDir)
		writeError(w, 500, "保存上传会话失败")
		return
	}
	session := &archiveUploadSession{
		info: ArchiveUploadSession{
			ID:        id,
			Filename:  filename,
			Size:      req.Size,
			SHA256:    checksum,
			StartedAt: ts,
		},
		tmpDir:  tmpDir,
		tmpPath: tmpPath,
	}
	a.archiveUploadMu.Lock()
	if a.archiveUploadSessions == nil {
		a.archiveUploadSessions = map[string]*archiveUploadSession{}
	}
	a.archiveUploadSessions[session.info.ID] = session
	a.archiveUploadMu.Unlock()
	writeJSON(w, 201, map[string]any{"upload": session.snapshot()})
}

// handleArchiveUploadSession handles:
//
//	GET  .../sessions/{id}            status
//	PUT  .../sessions/{id}            append chunk (X-RMO-Offset header)
//	POST .../sessions/{id}/complete   start async conversion job
func (a *App) handleArchiveUploadSession(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" || len(parts) > 2 {
		writeError(w, 404, "上传会话不存在或已过期")
		return
	}
	id := parts[0]
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	session := a.getArchiveUploadSession(id)
	if session == nil {
		writeError(w, 404, "上传会话不存在或已过期")
		return
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"upload": session.snapshot()})
	case action == "" && r.Method == http.MethodPut:
		a.handleArchiveUploadChunk(w, r, session)
	case action == "complete" && r.Method == http.MethodPost:
		a.handleArchiveUploadComplete(w, r, admin, session)
	case action == "" && r.Method == http.MethodDelete:
		a.handleCancelArchiveUploadSession(w, r, session)
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) handleArchiveUploadChunk(w http.ResponseWriter, r *http.Request, session *archiveUploadSession) {
	session.mu.Lock()
	defer session.mu.Unlock()
	offsetText := strings.TrimSpace(r.Header.Get("X-RMO-Offset"))
	offset, err := strconv.ParseInt(offsetText, 10, 64)
	if err != nil || offset < 0 {
		writeError(w, 400, "无效的上传参数")
		return
	}
	if offset != session.info.Received {
		writeError(w, 409, "上传偏移不匹配")
		return
	}
	remaining := session.info.Size - offset
	if remaining < 0 {
		writeError(w, 409, "上传偏移不匹配")
		return
	}
	limit := remaining
	if limit > archiveUploadChunkMax {
		limit = archiveUploadChunkMax
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeError(w, 400, "读取上传文件失败")
		return
	}
	if int64(len(data)) > remaining {
		writeError(w, 413, "上传文件过大")
		return
	}
	if len(data) == 0 {
		writeError(w, 400, "读取上传文件失败")
		return
	}
	if !a.checkDiskSpace(w, a.cfg.DataDir, int64(len(data))) {
		return
	}
	f, err := os.OpenFile(session.tmpPath, os.O_WRONLY, 0o600)
	if err != nil {
		writeError(w, 500, "写入上传文件失败")
		return
	}
	_, writeErr := f.WriteAt(data, offset)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		writeError(w, 500, "写入上传文件失败")
		return
	}
	newReceived := offset + int64(len(data))
	if err := a.store.UpdateArchiveUploadSessionReceived(session.info.ID, newReceived, now()); err != nil {
		writeError(w, 500, "保存上传进度失败")
		return
	}
	session.info.Received = newReceived
	writeJSON(w, 200, map[string]any{"upload": session.info})
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) dropArchiveUploadSession(session *archiveUploadSession) bool {
	a.archiveUploadMu.Lock()
	if a.archiveUploadSessions[session.info.ID] != session {
		a.archiveUploadMu.Unlock()
		return false
	}
	delete(a.archiveUploadSessions, session.info.ID)
	a.archiveUploadMu.Unlock()
	_ = a.store.DeleteArchiveUploadSession(session.info.ID)
	_ = os.RemoveAll(session.tmpDir)
	return true
}

func (a *App) handleArchiveUploadComplete(w http.ResponseWriter, r *http.Request, admin User, session *archiveUploadSession) {
	restoreEpoch := a.restoreEpoch.Load()
	session.mu.Lock()
	if session.info.Received != session.info.Size {
		session.mu.Unlock()
		writeError(w, 400, "上传尚未完成")
		return
	}
	if expected := session.info.SHA256; expected != "" {
		got, err := fileSHA256(session.tmpPath)
		if err != nil {
			session.mu.Unlock()
			writeError(w, 500, "读取上传文件失败")
			return
		}
		if got != expected {
			session.mu.Unlock()
			a.dropArchiveUploadSession(session)
			writeError(w, 400, "上传校验失败，请重新上传")
			return
		}
	}
	info := session.info
	tmpDir, tmpPath := session.tmpDir, session.tmpPath
	session.mu.Unlock()

	if !a.checkDiskSpace(w, a.cfg.DataDir, info.Size) {
		return
	}
	a.maintenanceMu.Lock()
	if a.restoreEpoch.Load() != restoreEpoch {
		a.maintenanceMu.Unlock()
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	outPath := a.newArchiveOutPath()
	if outPath == "" {
		a.maintenanceMu.Unlock()
		writeError(w, 500, "无法分配压缩包路径")
		return
	}
	a.archiveUploadMu.Lock()
	if existing := a.archiveUploadSessions[info.ID]; existing != session {
		a.archiveUploadMu.Unlock()
		a.maintenanceMu.Unlock()
		writeError(w, 404, "上传会话不存在或已过期")
		return
	}
	delete(a.archiveUploadSessions, info.ID)
	_ = a.store.DeleteArchiveUploadSession(info.ID)
	job := &archiveUploadJob{
		tmpDir: tmpDir,
		p: ArchiveUploadJob{
			ID:        randomToken(16),
			Filename:  info.Filename,
			Status:    "converting",
			StartedAt: now(),
		},
	}
	if a.archiveUploadJobs == nil {
		a.archiveUploadJobs = map[string]*archiveUploadJob{}
	}
	a.archiveUploadJobs[job.p.ID] = job
	a.archiveUploadMu.Unlock()
	adminCopy := admin
	ip := a.clientIP(r)
	a.startBackgroundJob(func() {
		a.runArchiveUploadJob(job, tmpDir, tmpPath, info.Filename, outPath, info.Size, adminCopy, ip)
	})
	a.maintenanceMu.Unlock()
	writeJSON(w, 202, map[string]any{"job": job.snapshot()})
}

func (a *App) handleCancelArchiveUploadSession(w http.ResponseWriter, r *http.Request, session *archiveUploadSession) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if !a.dropArchiveUploadSession(session) {
		writeError(w, 404, "上传会话不存在或已过期")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
