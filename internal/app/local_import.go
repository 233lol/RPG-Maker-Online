package app

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
)

type localImportSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type localImportResult struct {
	SourceDir string            `json:"source_dir"`
	Imported  []string          `json:"imported"`
	Unchanged []string          `json:"unchanged"`
	Skipped   []localImportSkip `json:"skipped"`
}

// localSaveDirs returns candidate save directories inside the original game
// directory (read-only). The web root's save folder comes first for MV, and the
// game root's save folder comes first for MZ.
func localSaveDirs(g Game) []string {
	candidates := []string{
		filepath.Join(g.WebRoot, "save"),
		filepath.Join(g.RootPath, "save"),
	}
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	for _, c := range candidates {
		clean := filepath.Clean(c)
		key := clean
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			key = real
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if st, err := os.Stat(clean); err == nil && st.IsDir() {
			out = append(out, clean)
		}
	}
	return out
}

// ImportLocalSaves copies save files from the original game's save folder into
// the user's cloud saves. The original files are only read, never modified.
func (a *App) ImportLocalSaves(user User, g Game) (localImportResult, error) {
	res := localImportResult{Imported: []string{}, Unchanged: []string{}, Skipped: []localImportSkip{}}
	kind := normalizeStorageKind(g.StorageKind)
	if kind == storageKindS3() || kind == storageKindSMB() || kind == storageKindRemote() {
		return res, errors.New("游戏已切换到远程存储，不能从原目录导入存档；请在切换前完成导入")
	}
	if isArchiveStorageKind(g.StorageKind) {
		return res, errors.New("游戏已转换为压缩包存储，不能从原目录导入存档；请在转换前完成导入")
	}
	if a.gameSavesDisabled(g) {
		return res, errors.New("该游戏已禁用存档")
	}
	maxSave := a.gameMaxSaveBytes(g)
	dirs := localSaveDirs(g)
	if len(dirs) == 0 {
		return res, errors.New("原游戏目录下没有找到 save 文件夹")
	}
	// Prefer a directory that actually contains files; fall back to the first one.
	source := dirs[0]
	for _, d := range dirs {
		if entries, err := os.ReadDir(d); err == nil && len(entries) > 0 {
			source = d
			break
		}
	}
	res.SourceDir = source
	root, err := os.OpenRoot(source)
	if err != nil {
		return res, errors.New("无法读取原目录的 save 文件夹")
	}
	defer root.Close()
	entries, err := os.ReadDir(source)
	if err != nil {
		return res, err
	}
	for i, entry := range entries {
		if i >= 200 {
			res.Skipped = append(res.Skipped, localImportSkip{Name: "(其余文件)", Reason: "单次最多导入 200 个文件"})
			break
		}
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		if !validSaveName(name) {
			res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "文件名不符合云存档命名规则"})
			continue
		}
		f, err := root.Open(name)
		if err != nil {
			res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "无法读取"})
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxSave+1))
		_ = f.Close()
		if readErr != nil {
			res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "读取失败"})
			continue
		}
		if int64(len(data)) > maxSave {
			res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "超过单文件大小上限"})
			continue
		}
		sha := sha256bytes(data)
		if cur, err := a.store.GetSaveFileByName(user.ID, g.ID, name); err == nil && !cur.Deleted && cur.SHA256 == sha {
			res.Unchanged = append(res.Unchanged, name)
			continue
		}
		if err := a.ensureDiskSpaceAt(a.cfg.DataDir, int64(len(data))); err != nil {
			res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "服务器磁盘空间不足"})
			continue
		}
		if _, err := a.store.ManagerPutSave(user.ID, g.ID, name, data, sha, "import-local", a.gameHistoryKeep(g)); err != nil {
			if errors.Is(err, errQuotaExceeded) {
				res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "超出账号存储配额"})
				continue
			}
			res.Skipped = append(res.Skipped, localImportSkip{Name: name, Reason: "写入数据库失败"})
			continue
		}
		res.Imported = append(res.Imported, name)
	}
	sort.Strings(res.Imported)
	sort.Strings(res.Unchanged)
	return res, nil
}
