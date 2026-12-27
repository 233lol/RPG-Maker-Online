package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	gameCatalogFormat  = "rmo-game-catalog"
	gameCatalogVersion = 1
	gameCatalogMaxBody = 4 << 20
	gameCatalogMaxList = 1000
)

// GameCatalogEntry is the portable metadata of one game. Storage paths and
// runtime-only fields are intentionally excluded so catalogs can be moved
// between servers.
type GameCatalogEntry struct {
	Key                string         `json:"key"`
	Name               string         `json:"name"`
	Engine             string         `json:"engine"`
	Version            string         `json:"version,omitempty"`
	Description        string         `json:"description,omitempty"`
	Tags               string         `json:"tags,omitempty"`
	Developer          string         `json:"developer,omitempty"`
	Publisher          string         `json:"publisher,omitempty"`
	ReleaseDate        string         `json:"release_date,omitempty"`
	SourceURL          string         `json:"source_url,omitempty"`
	Enabled            bool           `json:"enabled"`
	AccessMode         string         `json:"access_mode,omitempty"`
	RuntimeConfig      *RuntimeConfig `json:"runtime_config,omitempty"`
	LocalizedTags      []LocalizedTag `json:"localized_tags,omitempty"`
	Directory          string         `json:"directory,omitempty"`
	ContentFingerprint string         `json:"content_fingerprint,omitempty"`
}

// GameCatalogFile is the JSON document exchanged by catalog export/import.
type GameCatalogFile struct {
	Format     string             `json:"format"`
	Version    int                `json:"version"`
	ExportedAt int64              `json:"exported_at"`
	Games      []GameCatalogEntry `json:"games"`
}

// gameCatalogImportEntry uses pointers so absent fields keep their current
// value while explicit empty strings/lists clear them.
type gameCatalogImportEntry struct {
	Key           string          `json:"key"`
	Name          *string         `json:"name"`
	Version       *string         `json:"version"`
	Description   *string         `json:"description"`
	Tags          *string         `json:"tags"`
	Developer     *string         `json:"developer"`
	Publisher     *string         `json:"publisher"`
	ReleaseDate   *string         `json:"release_date"`
	SourceURL     *string         `json:"source_url"`
	Enabled       *bool           `json:"enabled"`
	AccessMode    *string         `json:"access_mode"`
	RuntimeConfig *RuntimeConfig  `json:"runtime_config"`
	LocalizedTags *[]LocalizedTag `json:"localized_tags"`
	Directory     string          `json:"directory"`
	Fingerprint   string          `json:"content_fingerprint"`
}

type gameCatalogFieldChange struct {
	Field string `json:"field"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

type gameCatalogGameChange struct {
	Key    string                   `json:"key"`
	Name   string                   `json:"name"`
	Fields []gameCatalogFieldChange `json:"fields"`
}

type gameCatalogImportItem struct {
	Index         int                      `json:"index"`
	Key           string                   `json:"key"`
	Name          string                   `json:"name"`
	MatchedGameID int64                    `json:"matched_game_id,omitempty"`
	MatchedName   string                   `json:"matched_game_name,omitempty"`
	MatchedBy     string                   `json:"matched_by,omitempty"`
	OK            bool                     `json:"ok"`
	Error         string                   `json:"error,omitempty"`
	Fields        []gameCatalogFieldChange `json:"fields,omitempty"`
}

type gameCatalogImportResult struct {
	Updated int                     `json:"updated"`
	Skipped int                     `json:"skipped"`
	Failed  int                     `json:"failed"`
	DryRun  bool                    `json:"dry_run,omitempty"`
	Errors  []string                `json:"errors"`
	Changes []gameCatalogGameChange `json:"changes,omitempty"`
	Items   []gameCatalogImportItem `json:"items,omitempty"`
}

func catalogDirName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = strings.TrimRight(s, "/")
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.TrimSpace(s)
}

func (s *Store) contentFingerprintsByGame() map[int64]string {
	out := map[int64]string{}
	rows, err := s.rdb().Query(`SELECT game_id, fingerprint FROM game_content_versions WHERE id IN (SELECT MAX(id) FROM game_content_versions GROUP BY game_id)`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var fp string
		if err := rows.Scan(&id, &fp); err == nil && fp != "" {
			out[id] = fp
		}
	}
	return out
}

// resolveCatalogGame matches an import entry by Key first, then falls back to
// the source directory name, exact game name, or current content fingerprint.
func (a *App) resolveCatalogGame(entry gameCatalogImportEntry, key string, allGames []Game, fpByID map[int64]string) (Game, string, error) {
	if g, err := a.store.GetGameByKey(key); err == nil {
		return g, "key", nil
	}
	if dir := catalogDirName(entry.Directory); dir != "" {
		var matches []Game
		for _, g := range allGames {
			if strings.EqualFold(catalogDirName(g.RootPath), dir) || strings.EqualFold(g.Key, dir) {
				matches = append(matches, g)
			}
		}
		if len(matches) == 1 {
			return matches[0], "directory", nil
		}
		if len(matches) > 1 {
			return Game{}, "", fmt.Errorf("按目录名匹配到多个游戏")
		}
	}
	if entry.Name != nil {
		name := strings.ToLower(strings.TrimSpace(*entry.Name))
		if name != "" {
			var matches []Game
			for _, g := range allGames {
				if strings.ToLower(strings.TrimSpace(g.Name)) == name {
					matches = append(matches, g)
				}
			}
			if len(matches) == 1 {
				return matches[0], "name", nil
			}
		}
	}
	if fp := strings.TrimSpace(entry.Fingerprint); fp != "" {
		var matches []Game
		for _, g := range allGames {
			cur := fpByID[g.ID]
			if cur == "" {
				if info, err := a.inspectGameContent(g); err == nil {
					cur = info.Fingerprint
					fpByID[g.ID] = cur
				}
			}
			if cur != "" && cur == fp {
				matches = append(matches, g)
			}
		}
		if len(matches) == 1 {
			return matches[0], "fingerprint", nil
		}
		if len(matches) > 1 {
			return Game{}, "", fmt.Errorf("按内容指纹匹配到多个游戏")
		}
	}
	return Game{}, "", fmt.Errorf("未找到游戏")
}

func (a *App) handleGameCatalogExport(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	games, err := a.store.ListGames(true)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	tagsByGame, _ := a.store.ListAllGameTags()
	catalog := GameCatalogFile{
		Format:     gameCatalogFormat,
		Version:    gameCatalogVersion,
		ExportedAt: now(),
		Games:      make([]GameCatalogEntry, 0, len(games)),
	}
	for _, g := range games {
		locTags := tagsByGame[g.ID]
		if len(locTags) == 0 {
			locTags = legacyLocalizedTags(g.Tags)
		}
		cfg := parseRuntimeConfig(g.RuntimeConfig)
		entry := GameCatalogEntry{
			Key:           g.Key,
			Name:          g.Name,
			Engine:        g.Engine,
			Version:       g.Version,
			Description:   g.Description,
			Tags:          g.Tags,
			Developer:     g.Developer,
			Publisher:     g.Publisher,
			ReleaseDate:   g.ReleaseDate,
			SourceURL:     g.SourceURL,
			Enabled:       g.Enabled,
			AccessMode:    normalizeGameAccessMode(g.AccessMode),
			LocalizedTags: locTags,
		}
		if info, err := a.inspectGameContent(g); err == nil {
			entry.ContentFingerprint = info.Fingerprint
		}
		if cfg.DisableCheat || cfg.DisableSaves || cfg.MaxSaveMB != 0 {
			c := cfg
			entry.RuntimeConfig = &c
		}
		catalog.Games = append(catalog.Games, entry)
	}
	payload, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		writeError(w, 500, "导出游戏目录失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="rmo-games-catalog.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	_, _ = w.Write(payload)
}

func (a *App) handleGameCatalogImport(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, gameCatalogMaxBody+1))
	if err != nil {
		writeError(w, 400, "读取导入内容失败")
		return
	}
	if int64(len(body)) > gameCatalogMaxBody {
		writeError(w, 413, "导入文件过大")
		return
	}
	var raw struct {
		Format  string                   `json:"format"`
		Version int                      `json:"version"`
		DryRun  bool                     `json:"dry_run"`
		Games   []gameCatalogImportEntry `json:"games"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		writeError(w, 400, "导入文件格式错误")
		return
	}
	if raw.Format != "" && raw.Format != gameCatalogFormat {
		writeError(w, 400, "不支持的目录文件格式")
		return
	}
	if raw.Version > gameCatalogVersion {
		writeError(w, 400, "目录文件版本过新")
		return
	}
	if len(raw.Games) == 0 || len(raw.Games) > gameCatalogMaxList {
		writeError(w, 400, "请提供 1-1000 个游戏条目")
		return
	}
	result := gameCatalogImportResult{Errors: []string{}, DryRun: raw.DryRun}
	result.Items = make([]gameCatalogImportItem, len(raw.Games))
	allGames, _ := a.store.ListGames(true)
	fpByID := a.store.contentFingerprintsByGame()
	updatedNames := []string{}
	for i, entry := range raw.Games {
		key := strings.TrimSpace(entry.Key)
		item := gameCatalogImportItem{Index: i + 1, Key: key}
		if entry.Name != nil {
			item.Name = strings.TrimSpace(*entry.Name)
		}
		fail := func(msg string) {
			result.Failed++
			result.Errors = append(result.Errors, msg)
			item.OK = false
			item.Error = msg
			result.Items[i] = item
		}
		if key == "" {
			fail(fmt.Sprintf("第 %d 项缺少游戏 Key", i+1))
			continue
		}
		g, matchedBy, err := a.resolveCatalogGame(entry, key, allGames, fpByID)
		if err != nil {
			fail(fmt.Sprintf("%s：%s", key, err.Error()))
			continue
		}
		item.MatchedGameID = g.ID
		item.MatchedName = g.Name
		item.MatchedBy = matchedBy
		u := GameMetadataUpdate{
			Name: g.Name, Description: g.Description, Tags: g.Tags,
			Developer: g.Developer, Publisher: g.Publisher, ReleaseDate: g.ReleaseDate,
			SourceURL: g.SourceURL, Enabled: g.Enabled,
		}
		version := g.Version
		accessMode := normalizeGameAccessMode(g.AccessMode)
		runtimeRaw := g.RuntimeConfig
		if entry.Name != nil {
			u.Name = strings.TrimSpace(*entry.Name)
		}
		item.Name = u.Name
		if u.Name == "" || utf8.RuneCountInString(u.Name) > 120 {
			fail(key + "：游戏名称需为 1-120 个字符")
			continue
		}
		if entry.Description != nil {
			u.Description = strings.TrimSpace(*entry.Description)
		}
		if utf8.RuneCountInString(u.Description) > 2000 {
			fail(key + "：简介太长")
			continue
		}
		if entry.Tags != nil {
			u.Tags = strings.TrimSpace(*entry.Tags)
		}
		if utf8.RuneCountInString(u.Tags) > 200 {
			fail(key + "：标签太长")
			continue
		}
		if entry.Developer != nil {
			u.Developer = strings.TrimSpace(*entry.Developer)
		}
		if entry.Publisher != nil {
			u.Publisher = strings.TrimSpace(*entry.Publisher)
		}
		if utf8.RuneCountInString(u.Developer) > 200 || utf8.RuneCountInString(u.Publisher) > 200 {
			fail(key + "：制作厂商信息太长")
			continue
		}
		if entry.ReleaseDate != nil {
			u.ReleaseDate = strings.TrimSpace(*entry.ReleaseDate)
		}
		if utf8.RuneCountInString(u.ReleaseDate) > 40 {
			fail(key + "：发行日期太长")
			continue
		}
		if entry.SourceURL != nil {
			u.SourceURL = strings.TrimSpace(*entry.SourceURL)
		}
		if utf8.RuneCountInString(u.SourceURL) > 500 {
			fail(key + "：来源链接太长")
			continue
		}
		if entry.Enabled != nil {
			u.Enabled = *entry.Enabled
		}
		if entry.AccessMode != nil {
			mode := strings.ToLower(strings.TrimSpace(*entry.AccessMode))
			if mode != "" && mode != gameAccessPublic && mode != gameAccessRestricted {
				fail(key + "：无效的访问权限模式")
				continue
			}
			if mode != "" {
				accessMode = mode
			}
		}
		if entry.Version != nil {
			version = strings.TrimSpace(*entry.Version)
			if len(version) > 64 {
				fail(key + "：版本号太长")
				continue
			}
		}
		if entry.RuntimeConfig != nil {
			if entry.RuntimeConfig.MaxSaveMB < 0 {
				fail(key + "：无效的存档上限")
				continue
			}
			b, _ := json.Marshal(entry.RuntimeConfig)
			runtimeRaw = string(b)
		}
		changes := gameCatalogGameChange{Key: g.Key, Name: u.Name, Fields: []gameCatalogFieldChange{}}
		add := func(field, oldVal, newVal string) {
			if oldVal != newVal {
				changes.Fields = append(changes.Fields, gameCatalogFieldChange{Field: field, Old: oldVal, New: newVal})
			}
		}
		add("name", g.Name, u.Name)
		add("description", g.Description, u.Description)
		add("tags", g.Tags, u.Tags)
		add("developer", g.Developer, u.Developer)
		add("publisher", g.Publisher, u.Publisher)
		add("release_date", g.ReleaseDate, u.ReleaseDate)
		add("source_url", g.SourceURL, u.SourceURL)
		add("enabled", fmt.Sprintf("%t", g.Enabled), fmt.Sprintf("%t", u.Enabled))
		add("access_mode", normalizeGameAccessMode(g.AccessMode), accessMode)
		add("version", g.Version, version)
		add("runtime_config", strings.TrimSpace(g.RuntimeConfig), strings.TrimSpace(runtimeRaw))
		if raw.DryRun {
			result.Updated++
			item.OK = true
			item.Fields = changes.Fields
			result.Items[i] = item
			if len(changes.Fields) > 0 {
				result.Changes = append(result.Changes, changes)
			}
			continue
		}
		existingTags, _ := a.store.GameTagsFor(g)
		newLocalized := existingTags
		if entry.LocalizedTags != nil {
			newLocalized = sanitizeGameLocalizedTags(*entry.LocalizedTags)
		} else {
			newLocalized = mergeLocalizedTagsWithLegacy(existingTags, u.Tags)
		}
		if err := a.store.UpdateGameMetadata(g.ID, u); err != nil {
			fail(key + "：保存失败")
			continue
		}
		if err := a.store.ReplaceGameTags(g.ID, newLocalized); err != nil {
			fail(key + "：保存标签失败")
			continue
		}
		if version != g.Version {
			if err := a.store.UpdateGameVersion(g.ID, version); err != nil {
				fail(key + "：保存版本失败")
				continue
			}
		}
		if accessMode != normalizeGameAccessMode(g.AccessMode) {
			if err := a.store.UpdateGameAccessMode(g.ID, accessMode); err != nil {
				fail(key + "：保存访问权限失败")
				continue
			}
		}
		if runtimeRaw != g.RuntimeConfig {
			if err := a.store.UpdateGameRuntimeConfig(g.ID, runtimeRaw); err != nil {
				fail(key + "：保存运行配置失败")
				continue
			}
		}
		result.Updated++
		item.OK = true
		item.Fields = changes.Fields
		result.Items[i] = item
		updatedNames = append(updatedNames, u.Name)
	}
	if result.Updated > 0 {
		a.audit(r, &admin, "", "game_catalog_import", fmt.Sprintf("导入游戏目录，更新 %d 个游戏：%s", result.Updated, strings.Join(updatedNames, "、")))
	}
	writeJSON(w, 200, result)
}
