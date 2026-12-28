package app

import (
	"database/sql"
	"errors"
)

const gameCols = `id,key,name,engine,root_path,web_root,title,version,icon_path,description,tags,developer,publisher,release_date,source_url,enabled,runtime_config,access_mode,created_at,updated_at,storage_kind,s3_bucket,s3_prefix,web_prefix,storage_backend_id`

func scanGame(sc interface{ Scan(...any) error }) (Game, error) {
	var g Game
	var enabled int
	err := sc.Scan(&g.ID, &g.Key, &g.Name, &g.Engine, &g.RootPath, &g.WebRoot, &g.Title, &g.Version, &g.IconPath, &g.Description, &g.Tags, &g.Developer, &g.Publisher, &g.ReleaseDate, &g.SourceURL, &enabled, &g.RuntimeConfig, &g.AccessMode, &g.CreatedAt, &g.UpdatedAt, &g.StorageKind, &g.S3Bucket, &g.S3Prefix, &g.WebPrefix, &g.BackendID)
	if errors.Is(err, sql.ErrNoRows) {
		return g, errNotFound
	}
	g.Enabled = enabled != 0
	if g.AccessMode == "" {
		g.AccessMode = gameAccessPublic
	}
	g.StorageKind = normalizeStorageKind(g.StorageKind)
	return g, err
}

// GameListEntry is the aggregated row returned by ListGameCards for the
// manager library/admin lists. It replaces several per-feature queries with a
// single SQL statement (user state, save totals, cover and rating stats).
type GameListEntry struct {
	Game
	Favorite        bool
	LastPlayedAt    *int64
	PlayCount       int
	PlaytimeSeconds int64
	Status          string
	StatusUpdatedAt int64
	SaveCount       int64
	SaveBytes       int64
	HasCover        bool
	RatingAvg       float64
	RatingCount     int
}

// ListGameCards returns games ordered by name with all per-user list fields in
// one round-trip. Admin callers receive disabled games and every restricted
// game; regular users only see enabled games they can access, matching
// gameAccess and the historical listGames visibility rules.
func (s *Store) ListGameCards(userID int64, admin bool) ([]GameListEntry, error) {
	includeAdmin := 0
	if admin {
		includeAdmin = 1
	}
	rows, err := s.rdb().Query(`
		WITH save_counts AS (
			SELECT game_id, COUNT(*) AS cnt, COALESCE(SUM(size),0) AS bytes
			FROM save_files
			WHERE user_id=? AND deleted_at IS NULL
			GROUP BY game_id
		), ratings AS (
			SELECT game_id, AVG(CAST(rating AS REAL)) AS avg, COUNT(*) AS cnt
			FROM game_reviews
			GROUP BY game_id
		)
		SELECT g.id,g.key,g.name,g.engine,g.root_path,g.web_root,g.title,g.version,g.icon_path,
		       g.description,g.tags,g.developer,g.publisher,g.release_date,g.source_url,
		       g.enabled,g.runtime_config,g.access_mode,g.created_at,g.updated_at,
		       g.storage_kind,g.s3_bucket,g.s3_prefix,g.web_prefix,g.storage_backend_id,
		       COALESCE(ug.favorite,0), ug.last_played_at, COALESCE(ug.play_count,0), COALESCE(ug.playtime_seconds,0),
		       COALESCE(ug.status,''), COALESCE(ug.status_updated_at,0),
		       COALESCE(sc.cnt,0), COALESCE(sc.bytes,0),
		       CASE WHEN c.game_id IS NULL THEN 0 ELSE 1 END,
		       COALESCE(r.avg,0), COALESCE(r.cnt,0)
		FROM games g
		LEFT JOIN user_games ug ON ug.user_id=? AND ug.game_id=g.id
		LEFT JOIN save_counts sc ON sc.game_id=g.id
		LEFT JOIN ratings r ON r.game_id=g.id
		LEFT JOIN game_covers c ON c.game_id=g.id
		WHERE g.deleted_at=0
		  AND (?=1 OR g.enabled=1)
		  AND (?=1 OR g.access_mode<>'restricted'
		       OR EXISTS(SELECT 1 FROM game_access ga WHERE ga.game_id=g.id AND ga.user_id=?)
		       OR EXISTS(SELECT 1 FROM game_group_access gga
		                 JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		                 WHERE gga.game_id=g.id AND ugm.user_id=?))
		ORDER BY LOWER(g.name)`,
		userID, userID, includeAdmin, includeAdmin, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameListEntry{}
	for rows.Next() {
		var e GameListEntry
		var enabled, favorite, hasCover int
		var lastPlayed sql.NullInt64
		if err := rows.Scan(
			&e.ID, &e.Key, &e.Name, &e.Engine, &e.RootPath, &e.WebRoot, &e.Title, &e.Version, &e.IconPath,
			&e.Description, &e.Tags, &e.Developer, &e.Publisher, &e.ReleaseDate, &e.SourceURL,
			&enabled, &e.RuntimeConfig, &e.AccessMode, &e.CreatedAt, &e.UpdatedAt,
			&e.StorageKind, &e.S3Bucket, &e.S3Prefix, &e.WebPrefix, &e.BackendID,
			&favorite, &lastPlayed, &e.PlayCount, &e.PlaytimeSeconds,
			&e.Status, &e.StatusUpdatedAt,
			&e.SaveCount, &e.SaveBytes, &hasCover, &e.RatingAvg, &e.RatingCount,
		); err != nil {
			return nil, err
		}
		e.Enabled = enabled != 0
		if e.AccessMode == "" {
			e.AccessMode = gameAccessPublic
		}
		e.StorageKind = normalizeStorageKind(e.StorageKind)
		e.Favorite = favorite != 0
		if lastPlayed.Valid {
			v := lastPlayed.Int64
			e.LastPlayedAt = &v
		}
		e.HasCover = hasCover != 0
		e.RatingAvg = roundRating(e.RatingAvg)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ListGames(includeDisabled bool) ([]Game, error) {
	q := `SELECT ` + gameCols + ` FROM games WHERE deleted_at=0`
	if !includeDisabled {
		q += ` AND enabled=1`
	}
	q += ` ORDER BY LOWER(name)`
	rows, err := s.rdb().Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []Game{}
	for rows.Next() {
		g, err := scanGame(rows)
		if err != nil {
			return nil, err
		}
		games = append(games, g)
	}
	return games, rows.Err()
}

func (s *Store) invalidateGameCache() {
	s.gameMu.Lock()
	for k := range s.gamesByID {
		delete(s.gamesByID, k)
	}
	for k := range s.gamesByKey {
		delete(s.gamesByKey, k)
	}
	for k := range s.gamesByRoot {
		delete(s.gamesByRoot, k)
	}
	s.gameMu.Unlock()
	s.bumpAllGameDetailCaches()
	s.invalidateBoot(0, 0)
}

func (s *Store) GetGame(id int64) (Game, error) {
	s.gameMu.RLock()
	g, ok := s.gamesByID[id]
	s.gameMu.RUnlock()
	if ok {
		return g, nil
	}
	s.gameMu.Lock()
	defer s.gameMu.Unlock()
	if g, ok = s.gamesByID[id]; ok {
		return g, nil
	}
	g, err := scanGame(s.rdb().QueryRow(`SELECT `+gameCols+` FROM games WHERE id=? AND deleted_at=0`, id))
	if err == nil {
		s.cacheGameLocked(g)
	}
	return g, err
}

func (s *Store) GetGameByKey(key string) (Game, error) {
	s.gameMu.RLock()
	g, ok := s.gamesByKey[key]
	s.gameMu.RUnlock()
	if ok {
		return g, nil
	}
	s.gameMu.Lock()
	defer s.gameMu.Unlock()
	if g, ok = s.gamesByKey[key]; ok {
		return g, nil
	}
	g, err := scanGame(s.rdb().QueryRow(`SELECT `+gameCols+` FROM games WHERE key=? AND deleted_at=0`, key))
	if err == nil {
		s.cacheGameLocked(g)
	}
	return g, err
}

func (s *Store) GetGameByRoot(root string) (Game, error) {
	s.gameMu.RLock()
	g, ok := s.gamesByRoot[root]
	s.gameMu.RUnlock()
	if ok {
		return g, nil
	}
	s.gameMu.Lock()
	defer s.gameMu.Unlock()
	if g, ok = s.gamesByRoot[root]; ok {
		return g, nil
	}
	g, err := scanGame(s.rdb().QueryRow(`SELECT `+gameCols+` FROM games WHERE root_path=? AND deleted_at=0`, root))
	if err == nil {
		s.cacheGameLocked(g)
	}
	return g, err
}

func (s *Store) cacheGameLocked(g Game) {
	if s.gamesByID == nil {
		s.gamesByID = map[int64]Game{}
	}
	if s.gamesByKey == nil {
		s.gamesByKey = map[string]Game{}
	}
	if s.gamesByRoot == nil {
		s.gamesByRoot = map[string]Game{}
	}
	s.gamesByID[g.ID] = g
	s.gamesByKey[g.Key] = g
	s.gamesByRoot[g.RootPath] = g
}

func (s *Store) CreateGame(g Game) (Game, error) {
	ts := now()
	g.StorageKind = normalizeStorageKind(g.StorageKind)
	switch g.StorageKind {
	case storageKindS3(), storageKindSMB(), storageKindRemote():
		if g.StorageKind == storageKindS3() {
			g.S3Prefix = normalizeObjectPrefix(g.S3Prefix)
		}
		g.WebPrefix = normalizeObjectPrefix(g.WebPrefix)
	case storageKindPack(), storageKindTar(), storageKindZip(), storageKind7z():
		g.WebPrefix = normalizeObjectPrefix(g.WebPrefix)
		g.S3Prefix = normalizeObjectPrefix(g.S3Prefix)
	default:
		g.StorageKind = storageKindLocal()
	}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := tx.QueryRow(`INSERT INTO games(key,name,engine,root_path,web_root,title,version,icon_path,description,tags,developer,publisher,release_date,source_url,enabled,storage_kind,s3_bucket,s3_prefix,web_prefix,storage_backend_id,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, g.Key, g.Name, g.Engine, g.RootPath, g.WebRoot, g.Title, g.Version, g.IconPath, g.Description, g.Tags, g.Developer, g.Publisher, g.ReleaseDate, g.SourceURL, boolInt(g.Enabled), g.StorageKind, g.S3Bucket, g.S3Prefix, g.WebPrefix, g.BackendID, ts, ts).Scan(&g.ID); err != nil {
			return err
		}
		return insertGameSourceTx(tx, g.ID, gameSourceFromFields(g.ID, g.StorageKind, g.BackendID, g.RootPath, g.WebRoot, g.S3Bucket, g.S3Prefix, g.WebPrefix, ""), ts)
	})
	if err != nil {
		return g, err
	}
	g.AccessMode = gameAccessPublic
	g.CreatedAt, g.UpdatedAt = ts, ts
	s.invalidateGameCache()
	return g, nil
}

func (s *Store) UpdateGameMeta(id int64, name, title, version, iconPath, description, tags string, enabled bool) error {
	_, err := s.db.Exec(`UPDATE games SET name=?, title=?, version=?, icon_path=?, description=?, tags=?, enabled=?, updated_at=? WHERE id=?`,
		name, title, version, iconPath, description, tags, boolInt(enabled), now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// GameMetadataUpdate holds the admin-editable game catalog metadata.
type GameMetadataUpdate struct {
	Name        string
	Description string
	Tags        string
	Developer   string
	Publisher   string
	ReleaseDate string
	SourceURL   string
	Enabled     bool
}

func updateGameMetadataTx(tx *sql.Tx, id int64, u GameMetadataUpdate) error {
	_, err := tx.Exec(`UPDATE games SET name=?, description=?, tags=?, developer=?, publisher=?, release_date=?, source_url=?, enabled=?, updated_at=? WHERE id=?`,
		u.Name, u.Description, u.Tags, u.Developer, u.Publisher, u.ReleaseDate, u.SourceURL, boolInt(u.Enabled), now(), id)
	return err
}

// UpdateGameMetadata updates all editable metadata while preserving scanned
// engine fields (title, version, icon). It invalidates the game cache. Later
// admin edits must go through this method.
func (s *Store) UpdateGameMetadata(id int64, u GameMetadataUpdate) error {
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, id); err != nil {
			return err
		}
		return updateGameMetadataTx(tx, id, u)
	})
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

func (s *Store) UpdateGameFields(id int64, name, description, tags string, enabled bool) error {
	_, err := s.db.Exec(`UPDATE games SET name=?, description=?, tags=?, enabled=?, updated_at=? WHERE id=?`, name, description, tags, boolInt(enabled), now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// UpdateGameRuntimeConfig stores the per-game runtime compatibility switches.
func (s *Store) UpdateGameRuntimeConfig(id int64, cfg string) error {
	_, err := s.db.Exec(`UPDATE games SET runtime_config=?, updated_at=? WHERE id=?`, cfg, now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// UpdateGameWebRootMeta updates fields not covered by UpdateGameMeta (web root
// and icon-derived metadata) and invalidates cached game rows.
func (s *Store) UpdateGameWebRootMeta(id int64, webRoot, metaJSON string) error {
	_, err := s.db.Exec(`UPDATE games SET web_root=?, meta_json=?, updated_at=? WHERE id=?`, webRoot, metaJSON, now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// UpdateGameScanMeta updates the scanned web root metadata (used by refresh for
// both local and object-storage games).
func (s *Store) UpdateGameScanMeta(id int64, webRoot, webPrefix, metaJSON string) error {
	webPrefix = normalizeObjectPrefix(webPrefix)
	_, err := s.db.Exec(`UPDATE games SET web_root=?, web_prefix=?, meta_json=?, updated_at=? WHERE id=?`, webRoot, webPrefix, metaJSON, now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// SwitchGameStorage atomically switches a game to the default env S3 backend.
func (s *Store) SwitchGameStorage(id int64, bucket, prefix, webPrefix, rootPath, webRoot string) error {
	return s.SwitchGameStorageBackend(id, 0, bucket, prefix, webPrefix, rootPath, webRoot)
}

// SwitchGameStorageBackend atomically switches a game to object storage. Keys,
// saves, reviews and access policies are untouched; root_path becomes the
// canonical s3:// URL and updated_at is bumped so caches and clients observe
// the change.
func (s *Store) SwitchGameStorageBackend(id, backendID int64, bucket, prefix, webPrefix, rootPath, webRoot string) error {
	prefix = normalizeObjectPrefix(prefix)
	webPrefix = normalizeObjectPrefix(webPrefix)
	return s.switchGameStorageRow(id, func(ts int64, tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE games SET storage_kind=?, storage_backend_id=?, s3_bucket=?, s3_prefix=?, web_prefix=?, root_path=?, web_root=?, updated_at=? WHERE id=?`,
			storageKindS3(), backendID, bucket, prefix, webPrefix, rootPath, webRoot, ts, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		return nil
	})
}

// SwitchGameStorageSMB atomically switches a game to a configured SMB share.
func (s *Store) SwitchGameStorageSMB(id, backendID int64, rootPath, webRoot, webPrefix string) error {
	webPrefix = normalizeObjectPrefix(webPrefix)
	return s.switchGameStorageRow(id, func(ts int64, tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE games SET storage_kind=?, storage_backend_id=?, s3_bucket=?, s3_prefix=?, web_prefix=?, root_path=?, web_root=?, updated_at=? WHERE id=?`,
			storageKindSMB(), backendID, "", "", webPrefix, rootPath, webRoot, ts, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		return nil
	})
}

func (s *Store) switchGameStorageRow(id int64, update func(ts int64, tx *sql.Tx) error) error {
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, id); err != nil {
			return err
		}
		old, err := scanGame(tx.QueryRow(`SELECT `+gameCols+` FROM games WHERE id=?`, id))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			return err
		}
		ts := now()
		if ts <= old.UpdatedAt {
			ts = old.UpdatedAt + 1
		}
		// Preserve the previous active location as a switchable source before
		// overwriting the game's storage columns.
		if err := insertGameSourceTx(tx, id, gameSourceFromGame(old), ts); err != nil {
			return err
		}
		if err := update(ts, tx); err != nil {
			return err
		}
		cur, err := scanGame(tx.QueryRow(`SELECT `+gameCols+` FROM games WHERE id=?`, id))
		if err != nil {
			return err
		}
		return insertGameSourceTx(tx, id, gameSourceFromGame(cur), ts)
	})
	if err != nil {
		return err
	}
	s.invalidateGameCache()
	return nil
}

// SwitchGameStoragePack atomically switches a game to the custom pack format
// (local file or a single S3 object). Original game directories are left
// untouched.
func (s *Store) SwitchGameStoragePack(id int64, rootPath, webRoot, webPrefix string) error {
	return s.SwitchGameStorageArchive(id, storageKindPack(), rootPath, webRoot, webPrefix)
}

func (s *Store) SwitchGameStorageTar(id int64, rootPath, webRoot, webPrefix string) error {
	return s.SwitchGameStorageArchive(id, storageKindTar(), rootPath, webRoot, webPrefix)
}

// SwitchGameStorageArchive atomically switches a game to pack or a directly
// read archive (tar/zip/7z) storage (local file or a single S3 object).
func (s *Store) SwitchGameStorageArchive(id int64, kind, rootPath, webRoot, webPrefix string) error {
	return s.SwitchGameStorageArchiveBackend(id, 0, kind, rootPath, webRoot, webPrefix)
}

func (s *Store) SwitchGameStorageArchiveBackend(id, backendID int64, kind, rootPath, webRoot, webPrefix string) error {
	kind = normalizeStorageKind(kind)
	if !isArchiveStorageKind(kind) {
		return errors.New("invalid archive storage kind")
	}
	webPrefix = normalizeObjectPrefix(webPrefix)
	return s.switchGameStorageRow(id, func(ts int64, tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE games SET storage_kind=?, storage_backend_id=?, s3_bucket=?, s3_prefix=?, web_prefix=?, root_path=?, web_root=?, updated_at=? WHERE id=?`,
			kind, backendID, "", "", webPrefix, rootPath, webRoot, ts, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		return nil
	})
}

func (s *Store) DeleteGame(id int64) error {
	err := s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM game_sources WHERE game_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM game_content_versions WHERE game_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM game_health WHERE game_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM game_content_backups WHERE game_id=?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM games WHERE id=?`, id)
		return err
	})
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

const (
	gameAccessPublic     = "public"
	gameAccessRestricted = "restricted"
)

func normalizeGameAccessMode(mode string) string {
	if mode == gameAccessRestricted {
		return gameAccessRestricted
	}
	return gameAccessPublic
}

// CanUserAccessGame reports whether the user may see and play the game.
// Public games are open to all enabled users; restricted games are visible to
// administrators and to users explicitly listed in game_access.
func (s *Store) CanUserAccessGame(userID, gameID int64) (bool, error) {
	var allowed int
	err := s.rdb().QueryRow(`SELECT CASE
		WHEN u.disabled<>0 THEN 0
		WHEN g.access_mode<>'restricted' THEN 1
		WHEN u.role='admin' THEN 1
		WHEN EXISTS(SELECT 1 FROM game_access ga WHERE ga.game_id=g.id AND ga.user_id=u.id) THEN 1
		WHEN EXISTS(SELECT 1 FROM game_group_access gga
		            JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		            WHERE gga.game_id=g.id AND ugm.user_id=u.id) THEN 1
		ELSE 0 END
		FROM users u JOIN games g ON g.id=? WHERE u.id=?`, gameID, userID).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return allowed != 0, nil
}

// AllowedGameIDs returns the set of restricted games explicitly granted to a
// user. Public games are not included; callers combine both checks.
func (s *Store) AllowedGameIDs(userID int64) (map[int64]bool, error) {
	rows, err := s.rdb().Query(`SELECT game_id FROM game_access WHERE user_id=?
		UNION
		SELECT gga.game_id FROM game_group_access gga
		JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		WHERE ugm.user_id=?`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var gid int64
		if err := rows.Scan(&gid); err != nil {
			return nil, err
		}
		out[gid] = true
	}
	return out, rows.Err()
}

func (s *Store) GetGameAccess(gameID int64) (string, []int64, []int64, error) {
	var mode string
	err := s.rdb().QueryRow(`SELECT access_mode FROM games WHERE id=?`, gameID).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil, errNotFound
	}
	if err != nil {
		return "", nil, nil, err
	}
	mode = normalizeGameAccessMode(mode)
	rows, err := s.rdb().Query(`SELECT user_id FROM game_access WHERE game_id=? ORDER BY user_id`, gameID)
	if err != nil {
		return "", nil, nil, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", nil, nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return "", nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return "", nil, nil, err
	}
	groupRows, err := s.rdb().Query(`SELECT group_id FROM game_group_access WHERE game_id=? ORDER BY group_id`, gameID)
	if err != nil {
		return "", nil, nil, err
	}
	defer groupRows.Close()
	groupIDs := []int64{}
	for groupRows.Next() {
		var id int64
		if err := groupRows.Scan(&id); err != nil {
			return "", nil, nil, err
		}
		groupIDs = append(groupIDs, id)
	}
	return mode, ids, groupIDs, groupRows.Err()
}

// SetGameAccess replaces a game's access policy. Changing the policy invalidates
// active runtime sessions and pending launch tickets for that game so a revoked
// player cannot keep playing through an old cookie or ticket.
// UpdateGameAccessMode changes a game's access mode. Switching to public clears
// existing per-user/group grants; switching to restricted keeps them (used by
// batch access switches). Changing the mode revokes active runtime sessions and
// pending launch tickets for the game so a public->restricted switch takes
// effect immediately instead of relying on stale cached sessions.
func (s *Store) UpdateGameAccessMode(gameID int64, mode string) error {
	mode = normalizeGameAccessMode(mode)
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockAccessTx(tx); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE games SET access_mode=?, updated_at=? WHERE id=?`, mode, now(), gameID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		if mode == gameAccessPublic {
			if _, err := tx.Exec(`DELETE FROM game_access WHERE game_id=?`, gameID); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM game_group_access WHERE game_id=?`, gameID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM runtime_sessions WHERE game_id=?`, gameID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM launch_tickets WHERE game_id=?`, gameID); err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		s.invalidateGameCache()
		s.clearRuntimeSessionCache()
	}
	return err
}

func (s *Store) SetGameAccess(gameID int64, mode string, userIDs, groupIDs []int64) error {
	mode = normalizeGameAccessMode(mode)
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockAccessTx(tx); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE games SET access_mode=?, updated_at=? WHERE id=?`, mode, now(), gameID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		if _, err := tx.Exec(`DELETE FROM game_access WHERE game_id=?`, gameID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM game_group_access WHERE game_id=?`, gameID); err != nil {
			return err
		}
		if mode == gameAccessRestricted {
			seenUsers := map[int64]bool{}
			for _, uid := range userIDs {
				if uid <= 0 || seenUsers[uid] {
					continue
				}
				seenUsers[uid] = true
				if _, err := tx.Exec(`INSERT INTO game_access(game_id,user_id,created_at) VALUES(?,?,?)`, gameID, uid, now()); err != nil {
					return err
				}
			}
			seenGroups := map[int64]bool{}
			for _, gid := range groupIDs {
				if gid <= 0 || seenGroups[gid] {
					continue
				}
				seenGroups[gid] = true
				if _, err := tx.Exec(`INSERT INTO game_group_access(game_id,group_id,created_at) VALUES(?,?,?)`, gameID, gid, now()); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`DELETE FROM runtime_sessions WHERE game_id=?`, gameID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM launch_tickets WHERE game_id=?`, gameID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.invalidateGameCache()
	s.clearRuntimeSessionCache()
	return nil
}

type UserGameState struct {
	Favorite        bool
	LastPlayedAt    *int64
	PlayCount       int
	PlaytimeSeconds int64
	Status          string
	StatusUpdatedAt int64
}

// validGameStatuses lists the per-user completion/progress statuses a player
// can set for a game. Empty string clears the status.
var validGameStatuses = map[string]bool{"": true, "want": true, "playing": true, "completed": true, "dropped": true}

func (s *Store) GetUserGameState(userID, gameID int64) (UserGameState, error) {
	var st UserGameState
	var fav int
	var lp sql.NullInt64
	err := s.rdb().QueryRow(`SELECT favorite,last_played_at,play_count,playtime_seconds,status,status_updated_at FROM user_games WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&fav, &lp, &st.PlayCount, &st.PlaytimeSeconds, &st.Status, &st.StatusUpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Favorite = fav != 0
	if lp.Valid {
		v := lp.Int64
		st.LastPlayedAt = &v
	}
	return st, nil
}

func (s *Store) MapUserGameStates(userID int64) (map[int64]UserGameState, error) {
	rows, err := s.rdb().Query(`SELECT game_id,favorite,last_played_at,play_count,playtime_seconds,status,status_updated_at FROM user_games WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]UserGameState{}
	for rows.Next() {
		var gid int64
		var fav int
		var lp sql.NullInt64
		var cnt int
		var pts int64
		var status string
		var statusAt int64
		if err := rows.Scan(&gid, &fav, &lp, &cnt, &pts, &status, &statusAt); err != nil {
			return nil, err
		}
		st := UserGameState{Favorite: fav != 0, PlayCount: cnt, PlaytimeSeconds: pts, Status: status, StatusUpdatedAt: statusAt}
		if lp.Valid {
			v := lp.Int64
			st.LastPlayedAt = &v
		}
		out[gid] = st
	}
	return out, rows.Err()
}

// SetUserGameStatus updates a player's completion/progress mark for a game and
// returns the resulting user game state.
func (s *Store) SetUserGameStatus(userID, gameID int64, status string) (UserGameState, error) {
	if !validGameStatuses[status] {
		return UserGameState{}, errors.New("invalid game status")
	}
	ts := now()
	if status == "" {
		ts = 0
	}
	_, err := s.db.Exec(`INSERT INTO user_games(user_id,game_id,status,status_updated_at) VALUES(?,?,?,?)
		ON CONFLICT(user_id,game_id) DO UPDATE SET
			status=CASE WHEN user_games.status=excluded.status THEN user_games.status ELSE excluded.status END,
			status_updated_at=CASE WHEN user_games.status=excluded.status THEN user_games.status_updated_at ELSE excluded.status_updated_at END`,
		userID, gameID, status, ts)
	if err != nil {
		return UserGameState{}, err
	}
	return s.GetUserGameState(userID, gameID)
}

func (s *Store) ToggleFavorite(userID, gameID int64) (bool, error) {
	_, err := s.db.Exec(`INSERT INTO user_games(user_id,game_id,favorite) VALUES(?,?,1)
		ON CONFLICT(user_id,game_id) DO UPDATE SET favorite=1-user_games.favorite`, userID, gameID)
	if err != nil {
		return false, err
	}
	var fav int
	err = s.db.QueryRow(`SELECT favorite FROM user_games WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&fav)
	return fav != 0, err
}
