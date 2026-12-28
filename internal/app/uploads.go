package app

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const uploadSessionTTL = int64(24 * 3600)
const uploadChunkMax = 8 << 20

var uploadIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

type UploadSession struct {
	ID          string `json:"id"`
	UserID      int64  `json:"-"`
	GameID      int64  `json:"-"`
	Name        string `json:"name"`
	BaseVersion int64  `json:"base_version"`
	TotalSize   int64  `json:"total_size"`
	Received    int64  `json:"received"`
	Reason      string `json:"-"`
	Encoding    string `json:"-"`
	CreatedAt   int64  `json:"-"`
}

func scanUploadSession(sc interface{ Scan(...any) error }) (*UploadSession, error) {
	var u UploadSession
	err := sc.Scan(&u.ID, &u.UserID, &u.GameID, &u.Name, &u.BaseVersion, &u.TotalSize, &u.Received, &u.Reason, &u.Encoding, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) FindResumableUpload(userID, gameID int64, name string, baseVersion, totalSize int64, encoding string) (*UploadSession, error) {
	row := s.rdb().QueryRow(`SELECT id,user_id,game_id,name,base_version,total_size,received,reason,encoding,created_at
		FROM upload_sessions WHERE user_id=? AND game_id=? AND name=? AND base_version=? AND total_size=? AND encoding=? AND created_at>=?
		ORDER BY created_at DESC LIMIT 1`, userID, gameID, name, baseVersion, totalSize, encoding, now()-uploadSessionTTL)
	u, err := scanUploadSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return u, err
}

func (s *Store) CreateUploadSession(userID, gameID int64, name string, baseVersion, totalSize int64, reason, encoding string) (*UploadSession, error) {
	id := randomToken(24)
	ts := now()
	if reason == "" {
		reason = "game"
	}
	_, err := s.db.Exec(`INSERT INTO upload_sessions(id,user_id,game_id,name,base_version,total_size,received,reason,encoding,created_at)
		VALUES(?,?,?,?,?,?,0,?,?,?)`, id, userID, gameID, name, baseVersion, totalSize, reason, encoding, ts)
	if err != nil {
		return nil, err
	}
	return &UploadSession{
		ID: id, UserID: userID, GameID: gameID, Name: name,
		BaseVersion: baseVersion, TotalSize: totalSize, Received: 0, Reason: reason, Encoding: encoding, CreatedAt: ts,
	}, nil
}

func (s *Store) GetUploadSession(id string) (*UploadSession, error) {
	row := s.rdb().QueryRow(`SELECT id,user_id,game_id,name,base_version,total_size,received,reason,encoding,created_at
		FROM upload_sessions WHERE id=?`, id)
	u, err := scanUploadSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return u, err
}

func (s *Store) AdvanceUploadSessionReceived(id string, expected, received int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE upload_sessions SET received=? WHERE id=? AND received=?`, received, id, expected)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

type uploadSessionLock struct {
	mu   sync.Mutex
	refs int
}

// lockUploadSession serializes chunk writes/finalization for one upload
// session. The per-session mutex is reference counted and removed from the map
// once no request is waiting on it, keeping memory bounded over time.
func (a *App) lockUploadSession(id string) func() {
	a.uploadSessionMu.Lock()
	if a.uploadSessionLocks == nil {
		a.uploadSessionLocks = map[string]*uploadSessionLock{}
	}
	lock := a.uploadSessionLocks[id]
	if lock == nil {
		lock = &uploadSessionLock{}
		a.uploadSessionLocks[id] = lock
	}
	lock.refs++
	a.uploadSessionMu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		a.uploadSessionMu.Lock()
		lock.refs--
		if lock.refs == 0 && a.uploadSessionLocks[id] == lock {
			delete(a.uploadSessionLocks, id)
		}
		a.uploadSessionMu.Unlock()
	}
}

func (s *Store) DeleteUploadSession(id string) error {
	_, err := s.db.Exec(`DELETE FROM upload_sessions WHERE id=?`, id)
	return err
}

func (s *Store) ListExpiredUploadSessions(cutoff int64) ([]UploadSession, error) {
	rows, err := s.rdb().Query(`SELECT id,user_id,game_id,name,base_version,total_size,received,reason,encoding,created_at
		FROM upload_sessions WHERE created_at<?`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UploadSession
	for rows.Next() {
		u, err := scanUploadSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (a *App) uploadsDir() string {
	return filepath.Join(a.cfg.DataDir, "uploads")
}

func (a *App) uploadPartPath(id string) string {
	return filepath.Join(a.uploadsDir(), id+".part")
}

func (a *App) cleanupExpiredUploads() {
	expired, err := a.store.ListExpiredUploadSessions(now() - uploadSessionTTL)
	if err != nil {
		return
	}
	for _, u := range expired {
		_ = os.Remove(a.uploadPartPath(u.ID))
		_ = a.store.DeleteUploadSession(u.ID)
	}
}

func (a *App) handleRuntimeUploads(w http.ResponseWriter, r *http.Request, g Game, u User, rest string) {
	if r.Method == http.MethodPost && rest == "uploads" {
		if a.rejectDisabledSaves(w, g) {
			return
		}
		a.cleanupExpiredUploads()
		var req struct {
			Name        string `json:"name"`
			BaseVersion int64  `json:"base_version"`
			TotalSize   int64  `json:"total_size"`
			Reason      string `json:"reason"`
			Encoding    string `json:"encoding"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if !validSaveName(req.Name) {
			writeError(w, 400, "非法存档文件名")
			return
		}
		maxSave := a.gameMaxSaveBytes(g)
		if req.BaseVersion < 0 || req.TotalSize < 0 || req.TotalSize > maxSave {
			writeError(w, 400, "无效的上传参数")
			return
		}
		if !a.checkDiskSpace(w, a.cfg.DataDir, req.TotalSize) {
			return
		}
		encoding := strings.ToLower(strings.TrimSpace(req.Encoding))
		if encoding != "" && encoding != "gzip" {
			writeError(w, 400, "不支持的上传编码")
			return
		}
		reason := truncateUTF8(strings.TrimSpace(req.Reason), 32)
		if reason == "" {
			reason = "game"
		}
		if existing, err := a.store.FindResumableUpload(u.ID, g.ID, req.Name, req.BaseVersion, req.TotalSize, encoding); err == nil {
			if st, statErr := os.Stat(a.uploadPartPath(existing.ID)); statErr == nil && st.Size() == existing.Received && existing.Received <= existing.TotalSize {
				writeJSON(w, 200, map[string]any{"id": existing.ID, "received": existing.Received})
				return
			}
			_ = a.store.DeleteUploadSession(existing.ID)
			_ = os.Remove(a.uploadPartPath(existing.ID))
		}
		if err := os.MkdirAll(a.uploadsDir(), 0o755); err != nil {
			writeError(w, 500, "创建上传会话失败")
			return
		}
		session, err := a.store.CreateUploadSession(u.ID, g.ID, req.Name, req.BaseVersion, req.TotalSize, reason, encoding)
		if err != nil {
			writeError(w, 500, "创建上传会话失败")
			return
		}
		f, err := os.OpenFile(a.uploadPartPath(session.ID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			_ = a.store.DeleteUploadSession(session.ID)
			writeError(w, 500, "创建上传会话失败")
			return
		}
		_ = f.Close()
		writeJSON(w, 200, map[string]any{"id": session.ID, "received": 0})
		return
	}
	if !strings.HasPrefix(rest, "uploads/") {
		writeError(w, 404, "not found")
		return
	}
	id := strings.TrimPrefix(rest, "uploads/")
	if !uploadIDRe.MatchString(id) {
		writeError(w, 400, "无效的上传会话")
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if a.rejectDisabledSaves(w, g) {
		return
	}
	unlockSession := a.lockUploadSession(id)
	defer unlockSession()
	session, err := a.store.GetUploadSession(id)
	if errors.Is(err, errNotFound) || (session != nil && (session.UserID != u.ID || session.GameID != g.ID)) {
		writeError(w, 404, "上传会话不存在或已过期")
		return
	}
	if err != nil {
		writeError(w, 500, "读取上传会话失败")
		return
	}
	if session.CreatedAt < now()-uploadSessionTTL {
		_ = a.store.DeleteUploadSession(id)
		_ = os.Remove(a.uploadPartPath(id))
		writeError(w, 404, "上传会话不存在或已过期")
		return
	}
	offset, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-RMO-Chunk-Offset")), 10, 64)
	if err != nil || offset < 0 {
		writeError(w, 400, "缺少或无效的分块偏移")
		return
	}
	if offset != session.Received {
		writeJSON(w, 409, map[string]any{"error": "offset mismatch", "received": session.Received})
		return
	}
	remaining := session.TotalSize - session.Received
	if remaining < 0 {
		remaining = 0
	}
	limit := remaining + 1
	if limit > uploadChunkMax+1 {
		limit = uploadChunkMax + 1
	}
	chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || int64(len(chunk)) > uploadChunkMax || int64(len(chunk)) > remaining {
		writeError(w, 413, "上传分块过大或超过文件总大小")
		return
	}
	if !a.checkDiskSpace(w, a.cfg.DataDir, int64(len(chunk))) {
		return
	}
	partPath := a.uploadPartPath(id)
	f, err := os.OpenFile(partPath, os.O_WRONLY, 0o644)
	if err != nil {
		writeError(w, 500, "写入上传文件失败")
		return
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		_ = f.Close()
		writeError(w, 500, "写入上传文件失败")
		return
	}
	if _, err := f.Write(chunk); err != nil {
		_ = f.Close()
		writeError(w, 500, "写入上传文件失败")
		return
	}
	_ = f.Close()
	newReceived := offset + int64(len(chunk))
	if newReceived < session.TotalSize {
		advanced, err := a.store.AdvanceUploadSessionReceived(id, offset, newReceived)
		if err != nil {
			writeError(w, 500, "更新上传进度失败")
			return
		}
		if !advanced {
			current, _ := a.store.GetUploadSession(id)
			received := int64(0)
			if current != nil {
				received = current.Received
			}
			writeJSON(w, 409, map[string]any{"error": "offset mismatch", "received": received})
			return
		}
		writeJSON(w, 200, map[string]any{"received": newReceived, "completed": false})
		return
	}
	data, err := os.ReadFile(partPath)
	if err != nil {
		writeError(w, 500, "读取上传文件失败")
		return
	}
	if session.Encoding == "gzip" {
		maxSave := a.gameMaxSaveBytes(g)
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			writeError(w, 400, "无效的压缩存档数据")
			return
		}
		decoded, readErr := io.ReadAll(io.LimitReader(zr, maxSave+1))
		_ = zr.Close()
		if readErr != nil {
			writeError(w, 400, "无效的压缩存档数据")
			return
		}
		if int64(len(decoded)) > maxSave {
			writeError(w, 413, "存档文件超过大小限制")
			return
		}
		data = decoded
	}
	if int64(len(data)) > a.gameMaxSaveBytes(g) {
		writeError(w, 413, "存档文件超过大小限制")
		return
	}
	if !a.checkDiskSpace(w, a.cfg.DataDir, int64(len(data))) {
		return
	}
	meta, putErr := a.store.PutSaveFile(u.ID, g.ID, session.Name, data, sha256bytes(data), session.BaseVersion, session.Reason, a.gameHistoryKeep(g))
	if errors.Is(putErr, errConflict) {
		cur, del, _ := a.store.CurrentSaveVersion(u.ID, g.ID, session.Name)
		writeJSON(w, 409, map[string]any{"error": "conflict", "code": "SAVE_CONFLICT", "version": cur, "deleted": del})
		return
	}
	if errors.Is(putErr, errQuotaExceeded) {
		writeError(w, 413, "超出账号存储配额，无法保存该存档，请联系管理员调整配额")
		return
	}
	if putErr != nil {
		writeError(w, 500, "保存失败")
		return
	}
	_ = a.store.DeleteUploadSession(id)
	_ = os.Remove(partPath)
	writeJSON(w, 200, map[string]any{"completed": true, "received": newReceived, "version": meta.Version, "save": meta})
}
