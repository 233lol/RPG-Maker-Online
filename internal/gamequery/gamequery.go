// Package gamequery holds the pure query-building logic for the admin game
// table: parameter parsing, SQL filter fragments and ordering clauses.
//
// It is deliberately free of database and HTTP handler dependencies so it can
// be unit tested in isolation and reused by other store queries.
package gamequery

import (
	"net/url"
	"strconv"
	"strings"
)

// Params are the normalized query parameters of the admin game table.
type Params struct {
	Q        string
	Access   string
	Engine   string
	Storage  string
	Status   string
	Health   string
	Tag      string
	Sort     string
	Order    string
	Page     int
	PageSize int
}

// Parse normalizes admin game table query parameters. Unknown values fall back
// to defaults instead of failing so stale bookmarked URLs remain usable.
func Parse(qv url.Values) Params {
	p := Params{
		Q:       strings.TrimSpace(qv.Get("q")),
		Access:  strings.ToLower(strings.TrimSpace(qv.Get("access"))),
		Engine:  strings.ToLower(strings.TrimSpace(qv.Get("engine"))),
		Storage: strings.ToLower(strings.TrimSpace(qv.Get("storage"))),
		Status:  strings.ToLower(strings.TrimSpace(qv.Get("status"))),
		Health:  strings.ToLower(strings.TrimSpace(qv.Get("health"))),
		Tag:     strings.TrimSpace(qv.Get("tag")),
		Sort:    strings.ToLower(strings.TrimSpace(qv.Get("sort"))),
		Order:   strings.ToLower(strings.TrimSpace(qv.Get("order"))),
	}
	switch p.Access {
	case "public", "restricted":
	default:
		p.Access = "all"
	}
	switch p.Engine {
	case "mv", "mz":
	default:
		p.Engine = "all"
	}
	switch p.Storage {
	case "local", "smb", "s3", "remote", "pack", "tar", "zip", "7z", "archive":
	default:
		p.Storage = "all"
	}
	switch p.Status {
	case "enabled", "disabled":
	default:
		p.Status = "all"
	}
	switch p.Health {
	case "ok", "error", "unchecked":
	default:
		p.Health = "all"
	}
	switch p.Sort {
	case "created", "updated", "playtime", "saves", "rating":
	default:
		p.Sort = "name"
	}
	if p.Order != "asc" && p.Order != "desc" {
		p.Order = "asc"
		if p.Sort != "name" {
			p.Order = "desc"
		}
	}
	p.Page = 1
	if n, err := strconv.Atoi(qv.Get("page")); err == nil && n > 0 {
		p.Page = n
	}
	p.PageSize = 20
	if n, err := strconv.Atoi(qv.Get("page_size")); err == nil && n > 0 {
		p.PageSize = n
	}
	if p.PageSize > 100 {
		p.PageSize = 100
	}
	return p
}

// HasFilter reports whether any filter (other than the access scope) is active.
func (p Params) HasFilter() bool {
	return p.Q != "" || p.Engine != "all" || p.Storage != "all" || p.Status != "all" || p.Tag != "" || p.Health != "all"
}

// bucketSQL mirrors adminGameStorageBucket in SQL so storage filters can be
// pushed down to the database.
const bucketSQL = `CASE
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) = 's3' THEN 's3'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) IN ('smb','cifs') THEN 'smb'
	WHEN LOWER(TRIM(COALESCE(g.storage_kind,''))) IN ('remote','node','agent') THEN 'remote'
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

const tagNormSQL = `LOWER(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(COALESCE(g.tags,''), ',', '|'), '，', '|'), ';', '|'), '；', '|'), ' ', '|'), '	', '|'), '
', '|'))`

// EscapeLikePattern escapes LIKE wildcards and the escape character itself.
func EscapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// Where builds the SQL WHERE clause (including the g.deleted_at=0 baseline)
// and its placeholder arguments for the admin game table query.
func Where(p Params, includeAccess bool) (string, []any) {
	where := []string{"g.deleted_at=0"}
	var args []any
	if p.Engine != "all" {
		where = append(where, "LOWER(TRIM(COALESCE(g.engine,'')))=?")
		args = append(args, p.Engine)
	}
	if p.Storage != "all" {
		if p.Storage == "archive" {
			where = append(where, "("+bucketSQL+") IN ('pack','tar','zip','7z')")
		} else {
			where = append(where, "("+bucketSQL+")=?")
			args = append(args, p.Storage)
		}
	}
	if p.Status == "enabled" {
		where = append(where, "g.enabled<>0")
	} else if p.Status == "disabled" {
		where = append(where, "g.enabled=0")
	}
	if p.Tag != "" {
		where = append(where, "('|' || "+tagNormSQL+" || '|') LIKE ? ESCAPE '\\'")
		args = append(args, "%|"+EscapeLikePattern(strings.ToLower(p.Tag))+"|%")
	}
	if p.Q != "" {
		pattern := "%" + EscapeLikePattern(strings.ToLower(p.Q)) + "%"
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

// Order returns the SQL ORDER BY clause for the admin game table query.
func Order(p Params) string {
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
