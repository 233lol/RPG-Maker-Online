package app

import (
	"database/sql"
	"sort"
	"strings"
)

// adminGameBucketSQL mirrors adminGameStorageBucket in SQL so storage filters
// can be pushed down to the database.
const adminGameBucketSQL = `CASE
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) = 's3' THEN 's3'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) IN ('smb','cifs') THEN 'smb'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) IN ('pack','archive','rmopk') THEN 'pack'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) = 'tar' THEN 'tar'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) = 'zip' THEN 'zip'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) = '7z' THEN '7z'
	WHEN (
		(SUBSTR(LOWER(TRIM(COALESCE(g.root_path,''))),1,2) = '\\' AND SUBSTR(LOWER(TRIM(COALESCE(g.root_path,''))),1,4) NOT IN ('\\?\','\\.\'))
		OR SUBSTR(LOWER(TRIM(COALESCE(g.root_path,''))),1,8) = '\\?\unc\'
		OR (SUBSTR(LOWER(TRIM(COALESCE(g.root_path,''))),1,2) = '//' AND SUBSTR(LOWER(TRIM(COALESCE(g.root_path,''))),1,4) NOT IN ('//?/','//./'))
		OR SUBSTR(LOWER(TRIM(COALESCE(g.root_path,''))),1,8) = '//?/unc/'
	) THEN 'smb'
	ELSE 'local'
END`

const adminGameTagNormSQL = `LOWER(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(COALESCE(g.tags,''), ',', '|'), '，', '|'), ';', '|'), '；', '|'), ' ', '|'), '	', '|'), '
', '|'))`

func escapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func adminGameQueryWhere(p adminGameQueryParams, includeAccess bool, args []any) (string, []any) {
	where := []string{"g.deleted_at=0"}
	if p.Engine != "all" {
		where = append(where, "LOWER(TRIM(COALESCE(g.engine,'')))=?")
		args = append(args, p.Engine)
	}
	if p.Storage != "all" {
		if p.Storage == "archive" {
			where = append(where, "("+adminGameBucketSQL+") IN ('pack','tar','zip','7z')")
		} else {
			where = append(where, "("+adminGameBucketSQL+")=?")
			args = append(args, p.Storage)
		}
	}
	if p.Status == "enabled" {
		where = append(where, "g.enabled<>0")
	} else if p.Status == "disabled" {
		where = append(where, "g.enabled=0")
	}
	if p.Tag != "" {
		where = append(where, "('|' || "+adminGameTagNormSQL+" || '|') LIKE ? ESCAPE '\\'")
		args = append(args, "%|"+escapeLikePattern(strings.ToLower(p.Tag))+"|%")
	}
	if p.Q != "" {
		pattern := "%" + escapeLikePattern(strings.ToLower(p.Q)) + "%"
		cols := []string{"g.name", "g.title", "g.key", "g.tags", "g.developer", "g.publisher", "g.version"}
		parts := make([]string, 0, len(cols))
		for _, col := range cols {
			parts = append(parts, "LOWER(COALESCE("+col+",'')) LIKE ? ESCAPE '\\'")
			args = append(args, pattern)
		}
		where = append(where, "("+strings.Join(parts, " OR ")+")")
	}
	switch p.Health {
	case "ok":
		where = append(where, "EXISTS (SELECT 1 FROM game_health gh WHERE gh.game_id=g.id AND gh.status='ok')")
	case "error":
		where = append(where, "EXISTS (SELECT 1 FROM game_health gh WHERE gh.game_id=g.id AND gh.status<>'ok')")
	case "unchecked":
		where = append(where, "NOT EXISTS (SELECT 1 FROM game_health gh WHERE gh.game_id=g.id)")
	}
	if includeAccess {
		if p.Access == "restricted" {
			where = append(where, "g.access_mode='restricted'")
		} else if p.Access == "public" {
			where = append(where, "g.access_mode<>'restricted'")
		}
	}
	return strings.Join(where, " AND "), args
}

func adminGameOrderSQL(p adminGameQueryParams) string {
	dir := "ASC"
	if p.Order == "desc" {
		dir = "DESC"
	}
	tie := ", LOWER(g.name) ASC, g.id ASC"
	switch p.Sort {
	case "created":
		return "g.created_at " + dir + tie
	case "updated":
		return "g.updated_at " + dir + tie
	case "playtime":
		return "COALESCE(ug.playtime_seconds,0) " + dir + tie
	case "saves":
		return "COALESCE(sc.bytes,0) " + dir + ", COALESCE(sc.cnt,0) " + dir + tie
	case "rating":
		return "CAST(ROUND(CAST(COALESCE(r.avg,0) AS NUMERIC), 2) AS REAL) " + dir + ", COALESCE(r.cnt,0) " + dir + tie
	default:
		return "LOWER(g.name) " + dir + ", g.id " + dir
	}
}

const adminGameQueryFrom = `WITH save_counts AS (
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
       COALESCE(sc.cnt,0), COALESCE(sc.bytes,0),
       CASE WHEN c.game_id IS NULL THEN 0 ELSE 1 END,
       COALESCE(r.avg,0), COALESCE(r.cnt,0)
FROM games g
LEFT JOIN user_games ug ON ug.user_id=? AND ug.game_id=g.id
LEFT JOIN save_counts sc ON sc.game_id=g.id
LEFT JOIN ratings r ON r.game_id=g.id
LEFT JOIN game_covers c ON c.game_id=g.id
WHERE `

func adminGameCountSQL(where string) string {
	return `WITH save_counts AS (
		SELECT game_id, COUNT(*) AS cnt, COALESCE(SUM(size),0) AS bytes
		FROM save_files
		WHERE user_id=? AND deleted_at IS NULL
		GROUP BY game_id
	), ratings AS (
		SELECT game_id, AVG(CAST(rating AS REAL)) AS avg, COUNT(*) AS cnt
		FROM game_reviews
		GROUP BY game_id
	)
	SELECT COUNT(*), COALESCE(SUM(CASE WHEN g.access_mode='restricted' THEN 1 ELSE 0 END),0)
	FROM games g
	LEFT JOIN user_games ug ON ug.user_id=? AND ug.game_id=g.id
	LEFT JOIN save_counts sc ON sc.game_id=g.id
	LEFT JOIN ratings r ON r.game_id=g.id
	LEFT JOIN game_covers c ON c.game_id=g.id
	WHERE ` + where
}

// QueryAdminGameCards applies filtering, counts, sorting and pagination in SQL.
func (s *Store) QueryAdminGameCards(userID int64, p adminGameQueryParams) ([]GameListEntry, int, map[string]int, int, error) {
	whereCounts, countCondArgs := adminGameQueryWhere(p, false, nil)
	argsCounts := append([]any{userID, userID}, countCondArgs...)
	var total, restricted int64
	if err := s.rdb().QueryRow(adminGameCountSQL(whereCounts), argsCounts...).Scan(&total, &restricted); err != nil {
		return nil, 0, nil, 0, err
	}
	counts := map[string]int{"all": int(total), "restricted": int(restricted), "public": int(total - restricted)}

	var totalAll int
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM games WHERE deleted_at=0`).Scan(&totalAll); err != nil {
		return nil, 0, nil, 0, err
	}

	wherePage, pageCondArgs := adminGameQueryWhere(p, true, nil)
	argsPage := append([]any{userID, userID}, pageCondArgs...)
	var visibleTotal int64
	if p.Access != "all" {
		if err := s.rdb().QueryRow(adminGameCountSQL(wherePage), argsPage...).Scan(&visibleTotal, new(int64)); err != nil {
			return nil, 0, nil, 0, err
		}
	} else {
		visibleTotal = total
	}
	pageSQL := adminGameQueryFrom + wherePage + " ORDER BY " + adminGameOrderSQL(p) + " LIMIT ? OFFSET ?"
	offset := (p.Page - 1) * p.PageSize
	if offset < 0 {
		offset = 0
	}
	argsPage = append(argsPage, p.PageSize, offset)
	rows, err := s.rdb().Query(pageSQL, argsPage...)
	if err != nil {
		return nil, 0, nil, 0, err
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
			&e.SaveCount, &e.SaveBytes, &hasCover, &e.RatingAvg, &e.RatingCount,
		); err != nil {
			return nil, 0, nil, 0, err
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
	if err := rows.Err(); err != nil {
		return nil, 0, nil, 0, err
	}
	return out, int(visibleTotal), counts, totalAll, nil
}

// AdminGameTagOptions returns the sorted unique tag list across all
// non-deleted games.
func (s *Store) AdminGameTagOptions() ([]string, error) {
	rows, err := s.rdb().Query(`SELECT tags FROM games WHERE deleted_at=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]string{}
	for rows.Next() {
		var tags string
		if err := rows.Scan(&tags); err != nil {
			return nil, err
		}
		for _, tag := range splitGameTags(tags) {
			key := strings.ToLower(tag)
			if _, ok := seen[key]; !ok {
				seen[key] = tag
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(seen))
	for _, tag := range seen {
		out = append(out, tag)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}
