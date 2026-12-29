package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// GameSource is a saved storage location for a game. A game's active location
// stays in the games table; game_sources keeps the active location plus any
// previously used or manually added alternatives so an administrator can
// switch between them without re-uploading or re-registering the game.
type GameSource struct {
	ID          int64  `json:"id"`
	GameID      int64  `json:"game_id"`
	Label       string `json:"label"`
	SourceKey   string `json:"-"`
	StorageKind string `json:"storage_kind"`
	BackendID   int64  `json:"storage_backend_id,omitempty"`
	RootPath    string `json:"root_path"`
	WebRoot     string `json:"web_root"`
	S3Bucket    string `json:"s3_bucket,omitempty"`
	S3Prefix    string `json:"s3_prefix,omitempty"`
	WebPrefix   string `json:"web_prefix,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// GameSourceView augments a source with display information and whether it is
// the game's currently active storage location.
type GameSourceView struct {
	GameSource
	BackendName string `json:"backend_name,omitempty"`
	Active      bool   `json:"active"`
}

func gameSourceKey(kind string, backendID int64, rootPath, s3Bucket, s3Prefix, webPrefix string) string {
	kind = normalizeStorageKind(kind)
	s3Prefix = normalizeObjectPrefix(s3Prefix)
	webPrefix = normalizeObjectPrefix(webPrefix)
	raw := fmt.Sprintf("%s\x1f%d\x1f%s\x1f%s\x1f%s\x1f%s", kind, backendID, strings.TrimSpace(rootPath), strings.ToLower(strings.TrimSpace(s3Bucket)), s3Prefix, webPrefix)
	return sha256hex(raw)
}

func gameSourceFromGame(g Game) GameSource {
	return gameSourceFromFields(g.ID, g.StorageKind, g.BackendID, g.RootPath, g.WebRoot, g.S3Bucket, g.S3Prefix, g.WebPrefix, "")
}

func gameSourceFromFields(gameID int64, kind string, backendID int64, rootPath, webRoot, s3Bucket, s3Prefix, webPrefix, label string) GameSource {
	kind = normalizeStorageKind(kind)
	s3Prefix = normalizeObjectPrefix(s3Prefix)
	webPrefix = normalizeObjectPrefix(webPrefix)
	return GameSource{
		GameID:      gameID,
		Label:       strings.TrimSpace(label),
		SourceKey:   gameSourceKey(kind, backendID, rootPath, s3Bucket, s3Prefix, webPrefix),
		StorageKind: kind,
		BackendID:   backendID,
		RootPath:    strings.TrimSpace(rootPath),
		WebRoot:     webRoot,
		S3Bucket:    strings.TrimSpace(s3Bucket),
		S3Prefix:    s3Prefix,
		WebPrefix:   webPrefix,
	}
}

func insertGameSourceTx(tx *sql.Tx, gameID int64, src GameSource, ts int64) error {
	if src.SourceKey == "" {
		src.SourceKey = gameSourceKey(src.StorageKind, src.BackendID, src.RootPath, src.S3Bucket, src.S3Prefix, src.WebPrefix)
	}
	_, err := tx.Exec(`INSERT INTO game_sources(game_id,label,source_key,storage_kind,storage_backend_id,root_path,web_root,s3_bucket,s3_prefix,web_prefix,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(game_id,source_key) DO NOTHING`,
		gameID, src.Label, src.SourceKey, normalizeStorageKind(src.StorageKind), src.BackendID, src.RootPath, src.WebRoot, src.S3Bucket, src.S3Prefix, normalizeObjectPrefix(src.WebPrefix), ts, ts)
	return err
}

func scanGameSource(sc interface{ Scan(...any) error }) (GameSource, error) {
	var s GameSource
	err := sc.Scan(&s.ID, &s.GameID, &s.Label, &s.SourceKey, &s.StorageKind, &s.BackendID, &s.RootPath, &s.WebRoot, &s.S3Bucket, &s.S3Prefix, &s.WebPrefix, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, errNotFound
	}
	s.StorageKind = normalizeStorageKind(s.StorageKind)
	return s, err
}

const gameSourceCols = `id,game_id,label,source_key,storage_kind,storage_backend_id,root_path,web_root,s3_bucket,s3_prefix,web_prefix,created_at,updated_at`

func (s *Store) ListGameSources(gameID int64) ([]GameSource, error) {
	rows, err := s.rdb().Query(`SELECT `+gameSourceCols+` FROM game_sources WHERE game_id=? ORDER BY id`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameSource{}
	for rows.Next() {
		src, err := scanGameSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *Store) GetGameSource(gameID, sourceID int64) (GameSource, error) {
	return scanGameSource(s.rdb().QueryRow(`SELECT `+gameSourceCols+` FROM game_sources WHERE game_id=? AND id=?`, gameID, sourceID))
}

func (s *Store) ListAllGameSources() ([]GameSource, error) {
	rows, err := s.rdb().Query(`SELECT ` + gameSourceCols + ` FROM game_sources ORDER BY game_id, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameSource{}
	for rows.Next() {
		src, err := scanGameSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// GameStorageLocationUpdate describes an in-place location change for a game's
// active storage (used after moving/renaming files on the primary backend or
// replacing a game's content). OldSourceKey identifies the existing active
// game_sources row that should be updated alongside the games row.
type GameStorageLocationUpdate struct {
	GameID       int64
	OldSourceKey string
	NewSource    GameSource
}

// ApplyStorageLocationChanges atomically updates active game locations and
// saved alternative sources after files were moved, renamed or replaced.
func (s *Store) ApplyStorageLocationChanges(gameUpdates []GameStorageLocationUpdate, sourceUpdates []GameSource) error {
	err := s.withTx(func(tx *sql.Tx) error {
		locked := map[int64]bool{}
		lock := func(gameID int64) error {
			if locked[gameID] {
				return nil
			}
			if err := s.lockGameTx(tx, gameID); err != nil {
				return err
			}
			locked[gameID] = true
			return nil
		}
		for _, u := range gameUpdates {
			if err := lock(u.GameID); err != nil {
				return err
			}
			var updatedAt int64
			if err := tx.QueryRow(`SELECT updated_at FROM games WHERE id=?`, u.GameID).Scan(&updatedAt); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return errNotFound
				}
				return err
			}
			ts := now()
			if ts <= updatedAt {
				ts = updatedAt + 1
			}
			ns := u.NewSource
			ns.GameID = u.GameID
			ns.StorageKind = normalizeStorageKind(ns.StorageKind)
			res, err := tx.Exec(`UPDATE games SET storage_kind=?, storage_backend_id=?, s3_bucket=?, s3_prefix=?, web_prefix=?, root_path=?, web_root=?, updated_at=? WHERE id=?`,
				ns.StorageKind, ns.BackendID, ns.S3Bucket, normalizeObjectPrefix(ns.S3Prefix), normalizeObjectPrefix(ns.WebPrefix), ns.RootPath, ns.WebRoot, ts, u.GameID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errNotFound
			}
			if u.OldSourceKey != "" {
				var sourceID int64
				err := tx.QueryRow(`SELECT id FROM game_sources WHERE game_id=? AND source_key=?`, u.GameID, u.OldSourceKey).Scan(&sourceID)
				if err == nil {
					if _, err := tx.Exec(`DELETE FROM game_sources WHERE game_id=? AND source_key=? AND id<>?`, u.GameID, ns.SourceKey, sourceID); err != nil {
						return err
					}
					if _, err := tx.Exec(`UPDATE game_sources SET label=?, source_key=?, storage_kind=?, storage_backend_id=?, root_path=?, web_root=?, s3_bucket=?, s3_prefix=?, web_prefix=?, updated_at=? WHERE id=? AND game_id=?`,
						ns.Label, ns.SourceKey, ns.StorageKind, ns.BackendID, ns.RootPath, ns.WebRoot, ns.S3Bucket, normalizeObjectPrefix(ns.S3Prefix), normalizeObjectPrefix(ns.WebPrefix), ts, sourceID, u.GameID); err != nil {
						return err
					}
				} else if errors.Is(err, sql.ErrNoRows) {
					if err := insertGameSourceTx(tx, u.GameID, ns, ts); err != nil {
						return err
					}
				} else {
					return err
				}
			}
		}
		for _, src := range sourceUpdates {
			if src.ID <= 0 {
				continue
			}
			if err := lock(src.GameID); err != nil {
				return err
			}
			src.StorageKind = normalizeStorageKind(src.StorageKind)
			if _, err := tx.Exec(`DELETE FROM game_sources WHERE game_id=? AND source_key=? AND id<>?`, src.GameID, src.SourceKey, src.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE game_sources SET label=?, source_key=?, storage_kind=?, storage_backend_id=?, root_path=?, web_root=?, s3_bucket=?, s3_prefix=?, web_prefix=?, updated_at=? WHERE id=? AND game_id=?`,
				src.Label, src.SourceKey, src.StorageKind, src.BackendID, src.RootPath, src.WebRoot, src.S3Bucket, normalizeObjectPrefix(src.S3Prefix), normalizeObjectPrefix(src.WebPrefix), now(), src.ID, src.GameID); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// EnsureGameSource records the game's current active configuration as a source
// when it is missing (for example for games registered before sources existed).
func (s *Store) EnsureGameSource(g Game) error {
	src := gameSourceFromGame(g)
	ts := now()
	_, err := s.db.Exec(`INSERT INTO game_sources(game_id,label,source_key,storage_kind,storage_backend_id,root_path,web_root,s3_bucket,s3_prefix,web_prefix,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(game_id,source_key) DO NOTHING`,
		g.ID, src.Label, src.SourceKey, src.StorageKind, src.BackendID, src.RootPath, src.WebRoot, src.S3Bucket, src.S3Prefix, src.WebPrefix, ts, ts)
	return err
}

// AddGameSource inserts a manually configured source for a game. Duplicate
// sources (same backend, location and web prefix) are rejected.
func (s *Store) AddGameSource(src GameSource) (GameSource, error) {
	ts := now()
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, src.GameID); err != nil {
			return err
		}
		var existingID int64
		err := tx.QueryRow(`SELECT id FROM game_sources WHERE game_id=? AND source_key=?`, src.GameID, src.SourceKey).Scan(&existingID)
		if err == nil {
			return errGameSourceExists
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return tx.QueryRow(`INSERT INTO game_sources(game_id,label,source_key,storage_kind,storage_backend_id,root_path,web_root,s3_bucket,s3_prefix,web_prefix,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			src.GameID, src.Label, src.SourceKey, src.StorageKind, src.BackendID, src.RootPath, src.WebRoot, src.S3Bucket, src.S3Prefix, src.WebPrefix, ts, ts).Scan(&src.ID)
	})
	if err != nil {
		return src, err
	}
	src.CreatedAt, src.UpdatedAt = ts, ts
	return src, nil
}

// DeleteGameSource removes a saved source that is not currently active.
func (s *Store) DeleteGameSource(gameID, sourceID int64) error {
	return s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, gameID); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM game_sources WHERE game_id=? AND id=?`, gameID, sourceID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		return nil
	})
}

// SelectGameSource switches the game's active storage columns to a saved
// source. The previous active source is preserved automatically.
func (s *Store) SelectGameSource(gameID, sourceID int64) (Game, error) {
	err := s.switchGameStorageRow(gameID, func(ts int64, tx *sql.Tx) error {
		src, err := scanGameSource(tx.QueryRow(`SELECT `+gameSourceCols+` FROM game_sources WHERE game_id=? AND id=?`, gameID, sourceID))
		if err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE games SET storage_kind=?, storage_backend_id=?, s3_bucket=?, s3_prefix=?, web_prefix=?, root_path=?, web_root=?, updated_at=? WHERE id=?`,
			normalizeStorageKind(src.StorageKind), src.BackendID, src.S3Bucket, normalizeObjectPrefix(src.S3Prefix), normalizeObjectPrefix(src.WebPrefix), src.RootPath, src.WebRoot, ts, gameID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		return nil
	})
	if err != nil {
		return Game{}, err
	}
	return s.GetGame(gameID)
}

var errGameSourceExists = errors.New("该存储源已存在")

func (a *App) gameSourceViews(g Game, sources []GameSource) []GameSourceView {
	names := map[int64]string{}
	if recs, err := a.store.ListStorageBackends(); err == nil {
		for _, rec := range recs {
			names[rec.ID] = rec.Name
		}
	}
	activeKey := gameSourceFromGame(g).SourceKey
	views := make([]GameSourceView, 0, len(sources))
	for _, src := range sources {
		v := GameSourceView{GameSource: src, Active: src.SourceKey == activeKey}
		if src.BackendID > 0 {
			v.BackendName = names[src.BackendID]
		} else if normalizeStorageKind(src.StorageKind) == storageKindS3() {
			v.BackendName = "default-s3"
		}
		views = append(views, v)
	}
	return views
}

func (a *App) gameSourcesResponse(g Game) ([]GameSourceView, error) {
	_ = a.store.EnsureGameSource(g)
	sources, err := a.store.ListGameSources(g.ID)
	if err != nil {
		return nil, err
	}
	return a.gameSourceViews(g, sources), nil
}

type gameSourceInput struct {
	Label       string `json:"label"`
	StorageKind string `json:"storage_kind"`
	BackendID   int64  `json:"storage_backend_id"`
	RootPath    string `json:"root_path"`
}

func normalizeSourceKindInput(kind, root string) string {
	req := strings.ToLower(strings.TrimSpace(kind))
	switch req {
	case storageKindLocal(), storageKindS3(), storageKindSMB(), storageKindRemote(), storageKindPack(), storageKindTar(), storageKindZip(), storageKind7z(), "cifs", "rmopk", "archive", "node", "agent":
		return normalizeStorageKind(req)
	}
	low := strings.ToLower(strings.TrimSpace(root))
	if strings.HasPrefix(low, "remote://") {
		return storageKindRemote()
	}
	if strings.HasPrefix(low, "s3://") {
		if _, p, ok := parseS3Ref(root); ok {
			if k := directArchiveKindForPath(p); k != "" {
				return k
			}
		}
		return storageKindS3()
	}
	if strings.HasPrefix(low, "smb://") {
		if _, rel, ok := parseSMBRef(root); ok {
			if k := directArchiveKindForPath(rel); k != "" {
				return k
			}
		}
		return storageKindSMB()
	}
	if k := directArchiveKindForPath(root); k != "" {
		return k
	}
	return storageKindLocal()
}

func (a *App) resolveGameSourceConfig(g Game, in gameSourceInput) (GameSource, error) {
	root := strings.TrimSpace(in.RootPath)
	if root == "" {
		return GameSource{}, errors.New("请填写存储源路径")
	}
	kind := normalizeSourceKindInput(in.StorageKind, root)
	low := strings.ToLower(root)
	backendID := in.BackendID
	var rootPath, bucket, prefix string
	var isS3 bool

	switch {
	case kind == storageKindS3():
		if !strings.HasPrefix(low, "s3://") {
			return GameSource{}, errors.New("无效的对象存储地址")
		}
		b, p, ok := parseS3Ref(root)
		if !ok {
			return GameSource{}, errors.New("无效的对象存储地址")
		}
		target, err := a.resolveS3Target(backendID)
		if err != nil {
			return GameSource{}, err
		}
		if !strings.EqualFold(b, target.bucket) {
			return GameSource{}, errors.New("对象存储地址必须使用配置的桶")
		}
		if cfgPrefix := target.defaultPrefix; cfgPrefix != "" && p != cfgPrefix && !strings.HasPrefix(p, cfgPrefix+"/") {
			return GameSource{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
		}
		rootPath, bucket, prefix, isS3 = canonicalS3Root(b, p), b, p, true
	case kind == storageKindSMB():
		refID, rel, ok := parseSMBRef(root)
		if !ok {
			return GameSource{}, errors.New("无效的 SMB 存储地址")
		}
		if backendID > 0 && backendID != refID {
			return GameSource{}, errors.New("SMB 存储地址与所选存储后端不匹配")
		}
		backendID = refID
		if _, err := a.resolveSMBTarget(backendID); err != nil {
			return GameSource{}, err
		}
		rootPath = canonicalSMBRoot(backendID, rel)
	case kind == storageKindRemote():
		refID, rel, ok := parseRemoteRef(root)
		if !ok {
			return GameSource{}, errors.New("无效的远程存储地址")
		}
		if backendID > 0 && backendID != refID {
			return GameSource{}, errors.New("远程存储地址与所选存储后端不匹配")
		}
		backendID = refID
		if _, err := a.resolveRemoteTarget(backendID); err != nil {
			return GameSource{}, err
		}
		rootPath = canonicalRemoteRoot(backendID, rel)
	case isArchiveStorageKind(kind):
		switch {
		case strings.HasPrefix(low, "s3://"):
			b, key, ok := parseS3Ref(root)
			if !ok || key == "" {
				return GameSource{}, errors.New("无效的对象存储地址")
			}
			target, err := a.resolveS3Target(backendID)
			if err != nil {
				return GameSource{}, err
			}
			if !strings.EqualFold(b, target.bucket) {
				return GameSource{}, errors.New("对象存储地址必须使用配置的桶")
			}
			if cfgPrefix := target.defaultPrefix; cfgPrefix != "" && key != cfgPrefix && !strings.HasPrefix(key, cfgPrefix+"/") {
				return GameSource{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
			}
			rootPath, isS3 = canonicalS3Root(b, key), true
		case strings.HasPrefix(low, "smb://"):
			refID, rel, ok := parseSMBRef(root)
			if !ok || rel == "" {
				return GameSource{}, errors.New("无效的 SMB 存储地址")
			}
			if backendID > 0 && backendID != refID {
				return GameSource{}, errors.New("SMB 存储地址与所选存储后端不匹配")
			}
			backendID = refID
			if _, err := a.resolveSMBTarget(backendID); err != nil {
				return GameSource{}, err
			}
			rootPath = canonicalSMBRoot(backendID, rel)
		case strings.HasPrefix(low, "remote://"):
			refID, rel, ok := parseRemoteRef(root)
			if !ok || rel == "" {
				return GameSource{}, errors.New("无效的远程存储地址")
			}
			if backendID > 0 && backendID != refID {
				return GameSource{}, errors.New("远程存储地址与所选存储后端不匹配")
			}
			backendID = refID
			if _, err := a.resolveRemoteTarget(backendID); err != nil {
				return GameSource{}, err
			}
			rootPath = canonicalRemoteRoot(backendID, rel)
		default:
			canonical, err := canonicalPath(root)
			if err != nil {
				return GameSource{}, errors.New("无效的压缩包路径")
			}
			st, statErr := os.Stat(canonical)
			if statErr != nil || !st.Mode().IsRegular() {
				return GameSource{}, errors.New("压缩包文件不存在")
			}
			if err := a.validateLocalBackendPath(backendID, canonical); err != nil {
				return GameSource{}, err
			}
			rootPath = canonical
		}
	default:
		if strings.HasPrefix(low, "s3://") || strings.HasPrefix(low, "smb://") || strings.HasPrefix(low, "remote://") {
			return GameSource{}, errors.New("无效的本地目录路径")
		}
		canonical, err := canonicalPath(root)
		if err != nil {
			return GameSource{}, errors.New("无效的本地目录路径")
		}
		st, statErr := os.Stat(canonical)
		if statErr != nil || !st.IsDir() {
			return GameSource{}, errors.New("本地目录不存在")
		}
		if err := a.validateLocalBackendPath(backendID, canonical); err != nil {
			return GameSource{}, err
		}
		rootPath = canonical
	}

	tg := g
	tg.StorageKind = kind
	tg.BackendID = backendID
	tg.RootPath = rootPath
	tg.S3Bucket, tg.S3Prefix = "", ""
	if isS3 && kind == storageKindS3() {
		tg.S3Bucket, tg.S3Prefix = bucket, prefix
	}
	tg.WebPrefix, tg.WebRoot = "", ""
	gfs, err := a.gameStorageFor(tg)
	if err != nil {
		return GameSource{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	baseName := sourceBaseName(kind, rootPath)
	var meta scannedMeta
	var ok bool
	if isArchiveStorageKind(kind) && kind != storageKindPack() {
		pfs, castOK := gfs.(*packGameFS)
		if !castOK {
			return GameSource{}, errors.New("无法读取该压缩包存储源")
		}
		meta, ok, err = detectDirectArchiveGameFS(ctx, pfs, baseName)
		if err != nil {
			return GameSource{}, err
		}
	} else {
		meta, ok = detectGameFS(ctx, gfs, baseName)
	}
	if !ok {
		return GameSource{}, errors.New("未在该存储源中检测到 RPG Maker MV / MZ 游戏")
	}
	if g.Engine != "" && !strings.EqualFold(meta.Engine, g.Engine) {
		return GameSource{}, errors.New("该存储源的游戏引擎与当前游戏不一致")
	}
	webPrefix := normalizeObjectPrefix(meta.WebPrefix)
	webRoot := ""
	switch {
	case isArchiveStorageKind(kind):
		webRoot = packPathDisplay(rootPath, webPrefix)
	case kind == storageKindS3():
		webRoot = canonicalS3WebRoot(bucket, prefix, webPrefix)
	case kind == storageKindSMB():
		_, rel, _ := parseSMBRef(rootPath)
		webRoot = canonicalSMBWebRoot(backendID, rel, webPrefix)
	case kind == storageKindRemote():
		_, rel, _ := parseRemoteRef(rootPath)
		webRoot = canonicalRemoteWebRoot(backendID, rel, webPrefix)
	default:
		webRoot = filepath.Join(rootPath, filepath.FromSlash(webPrefix))
	}
	src := gameSourceFromFields(g.ID, kind, backendID, rootPath, webRoot, "", "", webPrefix, in.Label)
	if kind == storageKindS3() {
		src.S3Bucket, src.S3Prefix = bucket, prefix
		src.SourceKey = gameSourceKey(kind, backendID, rootPath, bucket, prefix, webPrefix)
	}
	return src, nil
}

func sourceBaseName(kind, rootPath string) string {
	if strings.HasPrefix(strings.ToLower(rootPath), "s3://") {
		if _, p, ok := parseS3Ref(rootPath); ok {
			return path.Base(p)
		}
	}
	if strings.HasPrefix(strings.ToLower(rootPath), "smb://") {
		if _, rel, ok := parseSMBRef(rootPath); ok {
			return path.Base(rel)
		}
	}
	if strings.HasPrefix(strings.ToLower(rootPath), "remote://") {
		if _, rel, ok := parseRemoteRef(rootPath); ok {
			if rel == "" {
				return path.Base(strings.TrimSuffix(rootPath, "/"))
			}
			return path.Base(rel)
		}
	}
	return filepath.Base(rootPath)
}

func (a *App) validateLocalBackendPath(backendID int64, canonical string) error {
	if backendID <= 0 {
		return nil
	}
	target, err := a.resolveLocalBackendTarget(backendID)
	if err != nil {
		return err
	}
	if _, ok := relativeWithinRoot(target.rootPath, canonical); !ok {
		return errors.New("游戏目录必须位于该本地存储后端根目录内")
	}
	return nil
}

func gameWithSource(g Game, src GameSource) Game {
	g.StorageKind = normalizeStorageKind(src.StorageKind)
	g.BackendID = src.BackendID
	g.RootPath = src.RootPath
	g.WebRoot = src.WebRoot
	g.S3Bucket = src.S3Bucket
	g.S3Prefix = normalizeObjectPrefix(src.S3Prefix)
	g.WebPrefix = normalizeObjectPrefix(src.WebPrefix)
	return g
}

func writeGameSourceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errStorageUnavailable):
		writeError(w, 503, "无法访问该存储源")
	case errors.Is(err, errObjectStorageNotConfigured):
		writeError(w, 400, "对象存储未配置")
	case errors.Is(err, errStorageBackendNotFound):
		writeError(w, 400, "存储后端不存在")
	case errors.Is(err, errStorageBackendDisabled):
		writeError(w, 400, "存储后端已停用")
	default:
		writeError(w, 400, err.Error())
	}
}

func (a *App) handleAdminGameSources(w http.ResponseWriter, r *http.Request, admin User, gameID int64, rest []string) {
	g, err := a.store.GetGame(gameID)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		views, err := a.gameSourcesResponse(g)
		if err != nil {
			writeError(w, 500, "读取存储源失败")
			return
		}
		writeJSON(w, 200, map[string]any{"sources": views})
	case len(rest) == 0 && r.Method == http.MethodPost:
		a.addAdminGameSource(w, r, admin, g)
	case len(rest) == 1 && r.Method == http.MethodDelete:
		a.deleteAdminGameSource(w, r, admin, g, rest[0])
	case len(rest) == 2 && rest[1] == "select" && r.Method == http.MethodPost:
		a.selectAdminGameSource(w, r, admin, g, rest[0])
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) addAdminGameSource(w http.ResponseWriter, r *http.Request, admin User, g Game) {
	var in gameSourceInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	src, err := a.resolveGameSourceConfig(g, in)
	if err != nil {
		writeGameSourceError(w, err)
		return
	}
	src.Label = strings.TrimSpace(in.Label)
	_ = a.store.EnsureGameSource(g)
	added, err := a.store.AddGameSource(src)
	if err != nil {
		if errors.Is(err, errGameSourceExists) {
			writeError(w, 409, "该存储源已存在")
			return
		}
		writeError(w, 500, "保存存储源失败")
		return
	}
	a.audit(r, &admin, "", "game_source_add", fmt.Sprintf("%s：添加存储源 %s", g.Name, added.RootPath))
	views, _ := a.gameSourcesResponse(g)
	resp := map[string]any{"sources": views}
	for i := range views {
		if views[i].ID == added.ID {
			resp["source"] = views[i]
			break
		}
	}
	writeJSON(w, 200, resp)
}

func (a *App) selectAdminGameSource(w http.ResponseWriter, r *http.Request, admin User, g Game, sidRaw string) {
	sourceID, ok := parseID(sidRaw)
	if !ok {
		writeError(w, 400, "无效的存储源 ID")
		return
	}
	src, err := a.store.GetGameSource(g.ID, sourceID)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储源不存在")
			return
		}
		writeError(w, 500, "读取存储源失败")
		return
	}
	if src.SourceKey == gameSourceFromGame(g).SourceKey {
		writeJSON(w, 200, map[string]any{"game": g, "sources": a.mustGameSourceViews(g)})
		return
	}
	candidate := gameWithSource(g, src)
	if other, err := a.store.GetGameByRoot(candidate.RootPath); err == nil && other.ID != g.ID {
		writeError(w, 409, "该存储位置已被其他游戏使用")
		return
	}
	check := a.checkGameStorage(r.Context(), candidate)
	if !check.OK {
		msg := check.Error
		if msg == "" {
			msg = "存储资源不可用"
		}
		if msg == "无法访问该存储源" {
			writeError(w, 503, msg)
			return
		}
		writeError(w, 400, "无法切换到该存储源："+msg)
		return
	}
	oldCacheKey := ""
	if _, _, cacheOK := a.primaryCacheApplies(g); cacheOK {
		oldCacheKey = primaryCacheKeyForGame(g)
	}
	updated, err := a.store.SelectGameSource(g.ID, sourceID)
	if err != nil {
		if isUniqueConstraintError(err) {
			writeError(w, 409, "该存储位置已被其他游戏使用")
			return
		}
		writeError(w, 500, "切换存储源失败")
		return
	}
	if oldCacheKey != "" && a.primaryCache != nil {
		a.primaryCache.removeKey(oldCacheKey)
	}
	a.clearGameCaches()
	a.invalidateBootCache(0, g.ID)
	a.audit(r, &admin, "", "game_source_select", fmt.Sprintf("%s：切换到存储源 %s", g.Name, src.RootPath))
	writeJSON(w, 200, map[string]any{"game": updated, "sources": a.mustGameSourceViews(updated)})
}

func (a *App) deleteAdminGameSource(w http.ResponseWriter, r *http.Request, admin User, g Game, sidRaw string) {
	sourceID, ok := parseID(sidRaw)
	if !ok {
		writeError(w, 400, "无效的存储源 ID")
		return
	}
	src, err := a.store.GetGameSource(g.ID, sourceID)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储源不存在")
			return
		}
		writeError(w, 500, "读取存储源失败")
		return
	}
	if src.SourceKey == gameSourceFromGame(g).SourceKey {
		writeError(w, 409, "不能删除当前正在使用的存储源")
		return
	}
	if err := a.store.DeleteGameSource(g.ID, sourceID); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储源不存在")
			return
		}
		writeError(w, 500, "删除存储源失败")
		return
	}
	a.audit(r, &admin, "", "game_source_delete", fmt.Sprintf("%s：删除存储源 %s", g.Name, src.RootPath))
	writeJSON(w, 200, map[string]any{"sources": a.mustGameSourceViews(g)})
}

func (a *App) mustGameSourceViews(g Game) []GameSourceView {
	views, err := a.gameSourcesResponse(g)
	if err != nil {
		log.Printf("load game #%d sources: %v", g.ID, err)
		return []GameSourceView{}
	}
	return views
}
