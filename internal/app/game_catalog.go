package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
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
	Key           string         `json:"key"`
	Name          string         `json:"name"`
	Engine        string         `json:"engine"`
	Version       string         `json:"version,omitempty"`
	Description   string         `json:"description,omitempty"`
	Tags          string         `json:"tags,omitempty"`
	Developer     string         `json:"developer,omitempty"`
	Publisher     string         `json:"publisher,omitempty"`
	ReleaseDate   string         `json:"release_date,omitempty"`
	SourceURL     string         `json:"source_url,omitempty"`
	Enabled       bool           `json:"enabled"`
	AccessMode    string         `json:"access_mode,omitempty"`
	RuntimeConfig *RuntimeConfig `json:"runtime_config,omitempty"`
	LocalizedTags []LocalizedTag `json:"localized_tags,omitempty"`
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

type gameCatalogImportResult struct {
	Updated int                     `json:"updated"`
	Skipped int                     `json:"skipped"`
	Failed  int                     `json:"failed"`
	DryRun  bool                    `json:"dry_run,omitempty"`
	Errors  []string                `json:"errors"`
	Changes []gameCatalogGameChange `json:"changes,omitempty"`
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
	updatedNames := []string{}
	for i, entry := range raw.Games {
		key := strings.TrimSpace(entry.Key)
		if key == "" {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("第 %d 项缺少游戏 Key", i+1))
			continue
		}
		g, err := a.store.GetGameByKey(key)
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("%s：未找到游戏", key))
			continue
		}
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
		if u.Name == "" || len(u.Name) > 120 {
			result.Failed++
			result.Errors = append(result.Errors, key+"：游戏名称需为 1-120 个字符")
			continue
		}
		if entry.Description != nil {
			u.Description = strings.TrimSpace(*entry.Description)
		}
		if len(u.Description) > 2000 {
			result.Failed++
			result.Errors = append(result.Errors, key+"：简介太长")
			continue
		}
		if entry.Tags != nil {
			u.Tags = strings.TrimSpace(*entry.Tags)
		}
		if len(u.Tags) > 200 {
			result.Failed++
			result.Errors = append(result.Errors, key+"：标签太长")
			continue
		}
		if entry.Developer != nil {
			u.Developer = strings.TrimSpace(*entry.Developer)
		}
		if entry.Publisher != nil {
			u.Publisher = strings.TrimSpace(*entry.Publisher)
		}
		if len(u.Developer) > 200 || len(u.Publisher) > 200 {
			result.Failed++
			result.Errors = append(result.Errors, key+"：制作厂商信息太长")
			continue
		}
		if entry.ReleaseDate != nil {
			u.ReleaseDate = strings.TrimSpace(*entry.ReleaseDate)
		}
		if len(u.ReleaseDate) > 40 {
			result.Failed++
			result.Errors = append(result.Errors, key+"：发行日期太长")
			continue
		}
		if entry.SourceURL != nil {
			u.SourceURL = strings.TrimSpace(*entry.SourceURL)
		}
		if len(u.SourceURL) > 500 {
			result.Failed++
			result.Errors = append(result.Errors, key+"：来源链接太长")
			continue
		}
		if entry.Enabled != nil {
			u.Enabled = *entry.Enabled
		}
		if entry.AccessMode != nil {
			mode := strings.ToLower(strings.TrimSpace(*entry.AccessMode))
			if mode != "" && mode != gameAccessPublic && mode != gameAccessRestricted {
				result.Failed++
				result.Errors = append(result.Errors, key+"：无效的访问权限模式")
				continue
			}
			if mode != "" {
				accessMode = mode
			}
		}
		if entry.Version != nil {
			version = strings.TrimSpace(*entry.Version)
			if len(version) > 64 {
				result.Failed++
				result.Errors = append(result.Errors, key+"：版本号太长")
				continue
			}
		}
		if entry.RuntimeConfig != nil {
			if entry.RuntimeConfig.MaxSaveMB < 0 {
				result.Failed++
				result.Errors = append(result.Errors, key+"：无效的存档上限")
				continue
			}
			b, _ := json.Marshal(entry.RuntimeConfig)
			runtimeRaw = string(b)
		}
		if raw.DryRun {
			result.Updated++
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
			result.Failed++
			result.Errors = append(result.Errors, key+"：保存失败")
			continue
		}
		if err := a.store.ReplaceGameTags(g.ID, newLocalized); err != nil {
			result.Failed++
			result.Errors = append(result.Errors, key+"：保存标签失败")
			continue
		}
		if version != g.Version {
			if err := a.store.UpdateGameVersion(g.ID, version); err != nil {
				result.Failed++
				result.Errors = append(result.Errors, key+"：保存版本失败")
				continue
			}
		}
		if accessMode != normalizeGameAccessMode(g.AccessMode) {
			if err := a.store.UpdateGameAccessMode(g.ID, accessMode); err != nil {
				result.Failed++
				result.Errors = append(result.Errors, key+"：保存访问权限失败")
				continue
			}
		}
		if runtimeRaw != g.RuntimeConfig {
			if err := a.store.UpdateGameRuntimeConfig(g.ID, runtimeRaw); err != nil {
				result.Failed++
				result.Errors = append(result.Errors, key+"：保存运行配置失败")
				continue
			}
		}
		result.Updated++
		updatedNames = append(updatedNames, u.Name)
	}
	if result.Updated > 0 {
		a.audit(r, &admin, "", "game_catalog_import", fmt.Sprintf("导入游戏目录，更新 %d 个游戏：%s", result.Updated, strings.Join(updatedNames, "、")))
	}
	writeJSON(w, 200, result)
}
