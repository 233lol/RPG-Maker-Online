package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	gameContentVersionKeep  = 30
	gameContentCheckTimeout = 20 * time.Second
)

// GameContentFile is the digest of one key file used to fingerprint a game's
// content.
type GameContentFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// GameContentVersion is a recorded content fingerprint of a game source.
type GameContentVersion struct {
	ID          int64             `json:"id"`
	GameID      int64             `json:"game_id,omitempty"`
	Fingerprint string            `json:"fingerprint"`
	Engine      string            `json:"engine"`
	Version     string            `json:"version"`
	FileCount   int               `json:"file_count"`
	TotalBytes  int64             `json:"total_bytes"`
	Files       []GameContentFile `json:"files"`
	Reason      string            `json:"reason"`
	Note        string            `json:"note,omitempty"`
	Locked      bool              `json:"locked,omitempty"`
	CreatedAt   int64             `json:"created_at"`
}

// GameContentDiffEntry describes how one key file changed between two recorded
// content versions.
type GameContentDiffEntry struct {
	Path      string `json:"path"`
	Status    string `json:"status"` // added | removed | changed | unchanged
	OldSize   int64  `json:"old_size,omitempty"`
	NewSize   int64  `json:"new_size,omitempty"`
	OldSHA256 string `json:"old_sha256,omitempty"`
	NewSHA256 string `json:"new_sha256,omitempty"`
}

// GameContentCheck is returned by the content check/apply endpoints.
type GameContentCheck struct {
	Status      string                 `json:"status"` // baseline | up_to_date | changed | recorded
	Changed     bool                   `json:"changed"`
	Current     GameContentVersion     `json:"current"`
	Latest      *GameContentVersion    `json:"latest"`
	Diff        []GameContentDiffEntry `json:"diff"`
	GameVersion string                 `json:"game_version"`
}

func scanGameContentVersion(sc interface{ Scan(...any) error }) (GameContentVersion, error) {
	var v GameContentVersion
	var filesJSON string
	var locked int
	err := sc.Scan(&v.ID, &v.GameID, &v.Fingerprint, &v.Engine, &v.Version, &v.FileCount, &v.TotalBytes, &filesJSON, &v.Reason, &v.Note, &locked, &v.CreatedAt)
	if err != nil {
		return v, err
	}
	v.Locked = locked != 0
	if filesJSON != "" {
		_ = json.Unmarshal([]byte(filesJSON), &v.Files)
	}
	if v.Files == nil {
		v.Files = []GameContentFile{}
	}
	return v, nil
}

// InsertGameContentVersion stores a new recorded version and prunes older
// history beyond gameContentVersionKeep entries for the game.
func (s *Store) InsertGameContentVersion(v GameContentVersion) (GameContentVersion, error) {
	if v.Files == nil {
		v.Files = []GameContentFile{}
	}
	filesJSON, err := json.Marshal(v.Files)
	if err != nil {
		return v, err
	}
	if v.CreatedAt == 0 {
		v.CreatedAt = now()
	}
	locked := 0
	if v.Locked {
		locked = 1
	}
	err = s.withTx(func(tx *sql.Tx) error {
		if err := tx.QueryRow(`INSERT INTO game_content_versions
			(game_id,fingerprint,engine,version,file_count,total_bytes,files_json,reason,note,locked,created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			v.GameID, v.Fingerprint, v.Engine, v.Version, v.FileCount, v.TotalBytes, string(filesJSON), v.Reason, v.Note, locked, v.CreatedAt,
		).Scan(&v.ID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM game_content_versions WHERE game_id=? AND locked=0 AND id NOT IN (
			SELECT id FROM game_content_versions WHERE game_id=? ORDER BY id DESC LIMIT ?
		)`, v.GameID, v.GameID, gameContentVersionKeep)
		return err
	})
	return v, err
}

// ListGameContentVersions returns recorded content versions, newest first.
func (s *Store) ListGameContentVersions(gameID int64, limit int) ([]GameContentVersion, error) {
	if limit <= 0 || limit > 100 {
		limit = gameContentVersionKeep
	}
	rows, err := s.rdb().Query(`SELECT id,game_id,fingerprint,engine,version,file_count,total_bytes,files_json,reason,note,locked,created_at
		FROM game_content_versions WHERE game_id=? ORDER BY id DESC LIMIT ?`, gameID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameContentVersion{}
	for rows.Next() {
		v, err := scanGameContentVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// LatestGameContentVersion returns the newest recorded version for a game.
func (s *Store) LatestGameContentVersion(gameID int64) (GameContentVersion, bool, error) {
	row := s.rdb().QueryRow(`SELECT id,game_id,fingerprint,engine,version,file_count,total_bytes,files_json,reason,note,locked,created_at
		FROM game_content_versions WHERE game_id=? ORDER BY id DESC LIMIT 1`, gameID)
	v, err := scanGameContentVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return GameContentVersion{}, false, nil
	}
	if err != nil {
		return GameContentVersion{}, false, err
	}
	return v, true, nil
}

// GetGameContentVersion returns one recorded version belonging to gameID.
func (s *Store) GetGameContentVersion(gameID, id int64) (GameContentVersion, bool, error) {
	row := s.rdb().QueryRow(`SELECT id,game_id,fingerprint,engine,version,file_count,total_bytes,files_json,reason,note,locked,created_at
		FROM game_content_versions WHERE game_id=? AND id=?`, gameID, id)
	v, err := scanGameContentVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return GameContentVersion{}, false, nil
	}
	if err != nil {
		return GameContentVersion{}, false, err
	}
	return v, true, nil
}

// UpdateGameContentVersionMeta updates a version's note and/or lock flag.
func (s *Store) UpdateGameContentVersionMeta(gameID, id int64, note *string, locked *bool) (GameContentVersion, bool, error) {
	v, ok, err := s.GetGameContentVersion(gameID, id)
	if err != nil || !ok {
		return v, ok, err
	}
	if note != nil {
		v.Note = *note
	}
	if locked != nil {
		v.Locked = *locked
	}
	lockInt := 0
	if v.Locked {
		lockInt = 1
	}
	_, err = s.db.Exec(`UPDATE game_content_versions SET note=?, locked=? WHERE game_id=? AND id=?`, v.Note, lockInt, gameID, id)
	return v, true, err
}

// DeleteGameContentVersion deletes one unlocked version from a game's history.
func (s *Store) DeleteGameContentVersion(gameID, id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM game_content_versions WHERE game_id=? AND id=? AND locked=0`, gameID, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateGameVersion updates only the game's version metadata field.
func (s *Store) UpdateGameVersion(id int64, version string) error {
	_, err := s.db.Exec(`UPDATE games SET version=?, updated_at=? WHERE id=?`, version, now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// gameContentKeyFiles lists the small set of files that reliably identify a
// game build without hashing every asset.
// normalizeGameContentCheckFiles validates extra content-check paths relative
// to the game root. Returns false on traversal or excessive length/count.
func normalizeGameContentCheckFiles(raw []string) ([]string, bool) {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range raw {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
		p = strings.Trim(p, "/")
		if p == "" {
			continue
		}
		if len(p) > 200 || strings.Contains(p, "..") {
			return nil, false
		}
		clean, ok := cleanGameRel(p)
		if !ok || clean == "" {
			return nil, false
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) > 50 {
			return nil, false
		}
	}
	return out, true
}

func gameContentKeyFiles(webPrefix string, extra ...string) []string {
	candidates := []string{
		joinGameRel(webPrefix, "index.html"),
		"package.json",
		joinGameRel(webPrefix, "js/rpg_core.js"),
		joinGameRel(webPrefix, "js/rmmz_core.js"),
		joinGameRel(webPrefix, "js/rmmz_managers.js"),
		joinGameRel(webPrefix, "js/plugins.js"),
		joinGameRel(webPrefix, "data/System.json"),
		joinGameRel(webPrefix, "data/MapInfos.json"),
	}
	candidates = append(candidates, extra...)
	out := make([]string, 0, len(candidates))
	seen := map[string]bool{}
	for _, rel := range candidates {
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

// inspectGameContent fingerprints the game's current source files and reads
// the detected version metadata from package.json when present.
func (a *App) inspectGameContent(g Game) (GameContentVersion, error) {
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		return GameContentVersion{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), gameContentCheckTimeout)
	defer cancel()
	webPrefix := gameWebPrefix(g)
	files := []GameContentFile{}
	detectedVersion := ""
	for _, rel := range gameContentKeyFiles(webPrefix, parseRuntimeConfig(g.RuntimeConfig).ContentCheckFiles...) {
		info, err := gfs.Stat(ctx, rel)
		if err != nil {
			if errors.Is(err, errGameFileNotFound) {
				continue
			}
			return GameContentVersion{}, err
		}
		rc, _, err := gfs.Open(ctx, rel, 0, -1)
		if err != nil {
			if errors.Is(err, errGameFileNotFound) {
				continue
			}
			return GameContentVersion{}, err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, rc)
		closeErr := rc.Close()
		if copyErr != nil {
			return GameContentVersion{}, copyErr
		}
		if closeErr != nil {
			return GameContentVersion{}, closeErr
		}
		files = append(files, GameContentFile{Path: rel, Size: info.Size, SHA256: hex.EncodeToString(h.Sum(nil))})
	}
	if len(files) == 0 {
		return GameContentVersion{}, errGameFileNotFound
	}
	if raw, err := gfs.ReadFile(ctx, "package.json", 1<<20); err == nil {
		var pkg struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(trimBOM(raw), &pkg) == nil {
			detectedVersion = strings.TrimSpace(pkg.Version)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	fp := sha256.New()
	var totalBytes int64
	for _, f := range files {
		totalBytes += f.Size
		fmt.Fprintf(fp, "%s\x00%d\x00%s\n", f.Path, f.Size, f.SHA256)
	}
	version := detectedVersion
	if version == "" {
		version = g.Version
	}
	return GameContentVersion{
		GameID:      g.ID,
		Fingerprint: hex.EncodeToString(fp.Sum(nil)),
		Engine:      g.Engine,
		Version:     version,
		FileCount:   len(files),
		TotalBytes:  totalBytes,
		Files:       files,
		Reason:      "baseline",
		CreatedAt:   now(),
	}, nil
}

// latestContentFingerprints maps the newest recorded content fingerprint of
// each game back to that game.
func (s *Store) latestContentFingerprints() (map[string]Game, error) {
	rows, err := s.rdb().Query(`SELECT v.fingerprint, g.id, g.key, g.name
		FROM game_content_versions v
		JOIN games g ON g.id=v.game_id
		WHERE g.deleted_at=0 AND v.id IN (SELECT MAX(id) FROM game_content_versions GROUP BY game_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Game{}
	for rows.Next() {
		var fp string
		var g Game
		if err := rows.Scan(&fp, &g.ID, &g.Key, &g.Name); err != nil {
			return nil, err
		}
		out[fp] = g
	}
	return out, rows.Err()
}

func diffGameContent(oldFiles, newFiles []GameContentFile) []GameContentDiffEntry {
	oldByPath := make(map[string]GameContentFile, len(oldFiles))
	newByPath := make(map[string]GameContentFile, len(newFiles))
	paths := make([]string, 0, len(oldFiles)+len(newFiles))
	seen := map[string]bool{}
	for _, f := range oldFiles {
		oldByPath[f.Path] = f
		if !seen[f.Path] {
			seen[f.Path] = true
			paths = append(paths, f.Path)
		}
	}
	for _, f := range newFiles {
		newByPath[f.Path] = f
		if !seen[f.Path] {
			seen[f.Path] = true
			paths = append(paths, f.Path)
		}
	}
	sort.Strings(paths)
	out := make([]GameContentDiffEntry, 0, len(paths))
	for _, p := range paths {
		oldF, hadOld := oldByPath[p]
		newF, hasNew := newByPath[p]
		entry := GameContentDiffEntry{Path: p}
		switch {
		case !hadOld && hasNew:
			entry.Status = "added"
			entry.NewSize = newF.Size
			entry.NewSHA256 = newF.SHA256
		case hadOld && !hasNew:
			entry.Status = "removed"
			entry.OldSize = oldF.Size
			entry.OldSHA256 = oldF.SHA256
		case oldF.SHA256 != newF.SHA256 || oldF.Size != newF.Size:
			entry.Status = "changed"
			entry.OldSize, entry.NewSize = oldF.Size, newF.Size
			entry.OldSHA256, entry.NewSHA256 = oldF.SHA256, newF.SHA256
		default:
			entry.Status = "unchanged"
			entry.OldSize, entry.NewSize = oldF.Size, newF.Size
			entry.OldSHA256, entry.NewSHA256 = oldF.SHA256, newF.SHA256
		}
		out = append(out, entry)
	}
	return out
}

func (a *App) writeGameContentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errGameFileNotFound):
		writeError(w, 404, "游戏文件不存在")
	case errors.Is(err, errObjectStorageNotConfigured):
		writeError(w, 400, "对象存储未配置")
	case isStorageUnavailable(err):
		writeError(w, 503, "无法访问该存储源")
	default:
		writeError(w, 400, "读取游戏文件失败："+truncateUTF8(err.Error(), 200))
	}
}

func (a *App) handleAdminGameContent(w http.ResponseWriter, r *http.Request, admin User, id int64, rest []string) {
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	if len(rest) == 0 {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		versions, err := a.store.ListGameContentVersions(id, 0)
		if err != nil {
			writeError(w, 500, "读取内容版本失败")
			return
		}
		var latest *GameContentVersion
		if len(versions) > 0 {
			v := versions[0]
			latest = &v
		}
		backups, _ := a.store.ListGameContentBackups(id)
		writeJSON(w, 200, map[string]any{
			"latest":       latest,
			"versions":     versions,
			"backups":      backups,
			"game_version": g.Version,
		})
		return
	}
	if len(rest) == 1 && rest[0] == "rollback" {
		a.handleAdminGameContentRollback(w, r, admin, g)
		return
	}
	if len(rest) == 2 && rest[0] == "versions" {
		vid, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil || vid <= 0 {
			writeError(w, 400, "无效的内容版本")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			var req struct {
				Note   *string `json:"note"`
				Locked *bool   `json:"locked"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			if req.Note != nil {
				trimmed := strings.TrimSpace(*req.Note)
				if len(trimmed) > 500 {
					writeError(w, 400, "内容版本备注太长")
					return
				}
				req.Note = &trimmed
			}
			v, ok, err := a.store.UpdateGameContentVersionMeta(id, vid, req.Note, req.Locked)
			if err != nil {
				writeError(w, 500, "保存内容版本失败")
				return
			}
			if !ok {
				writeError(w, 404, "内容版本不存在")
				return
			}
			a.audit(r, &admin, "", "game_content_version_meta", fmt.Sprintf("%s：更新内容版本 #%d 备注/锁定", g.Name, vid))
			writeJSON(w, 200, map[string]any{"version": v})
			return
		case http.MethodDelete:
			v, ok, err := a.store.GetGameContentVersion(id, vid)
			if err != nil {
				writeError(w, 500, "读取内容版本失败")
				return
			}
			if !ok {
				writeError(w, 404, "内容版本不存在")
				return
			}
			if v.Locked {
				writeError(w, 400, "已锁定的内容版本不能删除（请先解锁）")
				return
			}
			deleted, err := a.store.DeleteGameContentVersion(id, vid)
			if err != nil {
				writeError(w, 500, "删除内容版本失败")
				return
			}
			if !deleted {
				writeError(w, 400, "已锁定的内容版本不能删除（请先解锁）")
				return
			}
			a.audit(r, &admin, "", "game_content_version_delete", fmt.Sprintf("%s：删除内容版本 #%d（%s）", g.Name, vid, shortHash(v.Fingerprint)))
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		default:
			writeError(w, 405, "method not allowed")
			return
		}
	}
	if len(rest) == 2 && rest[0] == "backups" {
		bid, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil || bid <= 0 {
			writeError(w, 400, "无效的内容备份")
			return
		}
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		restoreEpoch := a.restoreEpoch.Load()
		a.maintenanceMu.Lock()
		defer a.maintenanceMu.Unlock()
		if a.restoreEpoch.Load() != restoreEpoch {
			writeError(w, 409, "服务器数据已恢复，请重新发起操作")
			return
		}
		backup, ok, err := a.store.GetGameContentBackup(id, bid)
		if err != nil {
			writeError(w, 500, "读取内容备份失败")
			return
		}
		if !ok {
			writeError(w, 404, "内容备份不存在")
			return
		}
		deleted, err := a.store.DeleteGameContentBackup(id, bid)
		if err != nil {
			writeError(w, 500, "删除内容备份失败")
			return
		}
		if deleted && backup.File != "" {
			_ = os.Remove(filepath.Join(gameContentBackupDir(a.cfg.DataDir, id), filepath.Base(backup.File)))
		}
		a.audit(r, &admin, "", "game_content_backup_delete", fmt.Sprintf("%s：删除内容备份 #%d", g.Name, bid))
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if len(rest) != 1 || r.Method != http.MethodPost {
		writeError(w, 404, "not found")
		return
	}
	switch rest[0] {
	case "check":
		current, err := a.inspectGameContent(g)
		if err != nil {
			a.writeGameContentError(w, err)
			return
		}
		latest, hasLatest, err := a.store.LatestGameContentVersion(id)
		if err != nil {
			writeError(w, 500, "读取内容版本失败")
			return
		}
		if !hasLatest {
			current.Reason = "baseline"
			saved, err := a.store.InsertGameContentVersion(current)
			if err != nil {
				writeError(w, 500, "保存内容版本失败")
				return
			}
			writeJSON(w, 200, GameContentCheck{
				Status:      "baseline",
				Current:     saved,
				Latest:      &saved,
				Diff:        []GameContentDiffEntry{},
				GameVersion: g.Version,
			})
			return
		}
		if latest.Fingerprint == current.Fingerprint {
			writeJSON(w, 200, GameContentCheck{
				Status:      "up_to_date",
				Current:     current,
				Latest:      &latest,
				Diff:        diffGameContent(latest.Files, current.Files),
				GameVersion: g.Version,
			})
			return
		}
		writeJSON(w, 200, GameContentCheck{
			Status:      "changed",
			Changed:     true,
			Current:     current,
			Latest:      &latest,
			Diff:        diffGameContent(latest.Files, current.Files),
			GameVersion: g.Version,
		})
	case "apply":
		current, err := a.inspectGameContent(g)
		if err != nil {
			a.writeGameContentError(w, err)
			return
		}
		latest, hasLatest, err := a.store.LatestGameContentVersion(id)
		if err != nil {
			writeError(w, 500, "读取内容版本失败")
			return
		}
		if hasLatest && latest.Fingerprint == current.Fingerprint {
			writeJSON(w, 200, GameContentCheck{
				Status:      "up_to_date",
				Current:     current,
				Latest:      &latest,
				Diff:        diffGameContent(latest.Files, current.Files),
				GameVersion: g.Version,
			})
			return
		}
		reason := "update"
		if !hasLatest {
			reason = "baseline"
		}
		current.Reason = reason
		saved, err := a.store.InsertGameContentVersion(current)
		if err != nil {
			writeError(w, 500, "保存内容版本失败")
			return
		}
		status := "recorded"
		if !hasLatest {
			status = "baseline"
		}
		if current.Version != "" && current.Version != g.Version {
			if err := a.store.UpdateGameVersion(id, current.Version); err == nil {
				g.Version = current.Version
			}
		}
		oldVersion := ""
		if hasLatest {
			oldVersion = latest.Version
		}
		a.audit(r, &admin, "", "game_content_update", fmt.Sprintf("%s 内容版本：%s → %s（%s）", g.Name, oldVersion, current.Version, shortHash(saved.Fingerprint)))
		diff := []GameContentDiffEntry{}
		if hasLatest {
			diff = diffGameContent(latest.Files, current.Files)
		}
		writeJSON(w, 200, GameContentCheck{
			Status:      status,
			Changed:     hasLatest,
			Current:     saved,
			Latest:      &saved,
			Diff:        diff,
			GameVersion: g.Version,
		})
	default:
		writeError(w, 404, "not found")
	}
}

func shortHash(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
