package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"rpgmaker-online/internal/gamemeta"
)

// LocalizedTag aliases the catalog metadata tag type so game API responses and
// persisted rows share one shape.
type LocalizedTag = gamemeta.Tag

const (
	maxGameTags          = 64
	maxLocalizedTagLangs = 12
	maxTagNameBytes      = 200
	maxTagKeyBytes       = 300
)

func cleanGameTagName(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	s = strings.NewReplacer(",", "/", "，", "/").Replace(s)
	return truncateGameBytes(s, maxTagNameBytes)
}

func normalizeGameTagKey(s string) string {
	return strings.ToLower(strings.TrimSpace(gamemeta.NormalizeTagKey(s)))
}

func truncateGameBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := s
	for len(cut) > max {
		_, size := decodeLastRune(cut)
		if size <= 0 {
			break
		}
		cut = cut[:len(cut)-size]
	}
	return cut
}

func decodeLastRune(s string) (rune, int) {
	for i := len(s); i > 0; {
		i--
		if (s[i] & 0xC0) != 0x80 {
			return rune(s[i]), len(s) - i
		}
	}
	return 0, 0
}

func sanitizeGameLocalizedTags(tags []LocalizedTag) []LocalizedTag {
	out := make([]LocalizedTag, 0, len(tags))
	byKey := map[string]int{}
	for _, tag := range tags {
		names := map[string]string{}
		for rawLang, rawName := range tag.Names {
			lang := sanitizeTagLang(rawLang)
			name := cleanGameTagName(rawName)
			if lang == "" || name == "" {
				continue
			}
			names[lang] = name
		}
		if len(names) == 0 {
			continue
		}
		key := normalizeGameTagKey(tag.Key)
		if key == "" {
			for _, lang := range sortedTagLangs(names) {
				if key = normalizeGameTagKey(names[lang]); key != "" {
					break
				}
			}
		}
		if key == "" {
			continue
		}
		key = truncateGameBytes(key, maxTagKeyBytes)
		if idx, ok := byKey[key]; ok {
			for lang, name := range names {
				if _, exists := out[idx].Names[lang]; !exists {
					out[idx].Names[lang] = name
				}
			}
			continue
		}
		if len(out) >= maxGameTags {
			continue
		}
		byKey[key] = len(out)
		out = append(out, LocalizedTag{Key: key, Names: names})
	}
	return out
}

func sanitizeTagLang(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "_", "-"))
	if s == "" {
		return "und"
	}
	if len(s) > 24 {
		s = s[:24]
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "und"
	}
	return b.String()
}

func firstGameTagName(tag LocalizedTag) string {
	for _, lang := range []string{"zh-CN", "und", "ja-JP", "en-US", "zh-TW", "ko-KR"} {
		if name := strings.TrimSpace(tag.Names[lang]); name != "" {
			return name
		}
	}
	for _, lang := range sortedTagLangs(tag.Names) {
		if name := strings.TrimSpace(tag.Names[lang]); name != "" {
			return name
		}
	}
	return ""
}

func sortedTagLangs(names map[string]string) []string {
	langs := make([]string, 0, len(names))
	for lang := range names {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	return langs
}

// legacyLocalizedTags converts a legacy space/comma-separated tag string into
// language-neutral manual tag entries.
func legacyLocalizedTags(tags string) []LocalizedTag {
	names := splitGameTags(tags)
	out := make([]LocalizedTag, 0, len(names))
	for _, name := range names {
		clean := cleanGameTagName(name)
		key := normalizeGameTagKey(clean)
		if clean == "" || key == "" {
			continue
		}
		out = append(out, LocalizedTag{Key: key, Names: map[string]string{"und": clean}})
	}
	return sanitizeGameLocalizedTags(out)
}

// mergeLocalizedTagsWithLegacy keeps rich localized entries for tags that are
// still present after a legacy string edit (e.g. the admin added one tag) and
// turns newly typed tags into manual entries.
func mergeLocalizedTagsWithLegacy(existing []LocalizedTag, legacy string) []LocalizedTag {
	names := splitGameTags(legacy)
	alias := map[string]int{}
	markAlias := func(aliasName string, idx int) {
		k := normalizeGameTagKey(aliasName)
		if k == "" {
			return
		}
		if _, exists := alias[k]; !exists {
			alias[k] = idx
		}
	}
	for i, tag := range existing {
		markAlias(tag.Key, i)
		for _, name := range tag.Names {
			markAlias(name, i)
		}
	}
	out := make([]LocalizedTag, 0, len(names))
	used := map[int]bool{}
	seen := map[string]bool{}
	for _, name := range names {
		clean := cleanGameTagName(name)
		key := normalizeGameTagKey(clean)
		if clean == "" || key == "" {
			continue
		}
		if idx, ok := alias[key]; ok && !used[idx] {
			used[idx] = true
			out = append(out, existing[idx])
			continue
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, LocalizedTag{Key: key, Names: map[string]string{"und": clean}})
	}
	return sanitizeGameLocalizedTags(out)
}

func insertGameTagsTx(tx *sql.Tx, gameID int64, clean []LocalizedTag) error {
	if _, err := tx.Exec(`DELETE FROM game_tags WHERE game_id=?`, gameID); err != nil {
		return err
	}
	position := 0
	for _, tag := range clean {
		for _, lang := range sortedTagLangs(tag.Names) {
			name := tag.Names[lang]
			if _, err := tx.Exec(`INSERT INTO game_tags(game_id,tag_key,lang,name,position) VALUES(?,?,?,?,?)`,
				gameID, tag.Key, lang, name, position); err != nil {
				return err
			}
		}
		position++
	}
	return nil
}

func (s *Store) ReplaceGameTags(gameID int64, tags []LocalizedTag) error {
	clean := sanitizeGameLocalizedTags(tags)
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, gameID); err != nil {
			return err
		}
		return insertGameTagsTx(tx, gameID, clean)
	})
	if err != nil {
		return err
	}
	s.invalidateGameCache()
	return nil
}

func scanLocalizedTags(rows *sql.Rows) ([]LocalizedTag, error) {
	var out []LocalizedTag
	index := map[string]int{}
	for rows.Next() {
		var key, lang, name string
		var position int
		if err := rows.Scan(&key, &lang, &name, &position); err != nil {
			return nil, err
		}
		if idx, ok := index[key]; ok {
			if _, exists := out[idx].Names[lang]; !exists {
				out[idx].Names[lang] = name
			}
			continue
		}
		index[key] = len(out)
		out = append(out, LocalizedTag{Key: key, Names: map[string]string{lang: name}})
	}
	return out, rows.Err()
}

func (s *Store) GetGameTags(gameID int64) ([]LocalizedTag, error) {
	rows, err := s.rdb().Query(`SELECT tag_key, lang, name, position FROM game_tags WHERE game_id=? ORDER BY position, tag_key, lang`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLocalizedTags(rows)
}

func (s *Store) ListAllGameTags() (map[int64][]LocalizedTag, error) {
	rows, err := s.rdb().Query(`SELECT game_id, tag_key, lang, name, position FROM game_tags ORDER BY game_id, position, tag_key, lang`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]LocalizedTag{}
	index := map[int64]map[string]int{}
	for rows.Next() {
		var gameID int64
		var key, lang, name string
		var position int
		if err := rows.Scan(&gameID, &key, &lang, &name, &position); err != nil {
			return nil, err
		}
		if index[gameID] == nil {
			index[gameID] = map[string]int{}
		}
		if idx, ok := index[gameID][key]; ok {
			if _, exists := out[gameID][idx].Names[lang]; !exists {
				out[gameID][idx].Names[lang] = name
			}
			continue
		}
		index[gameID][key] = len(out[gameID])
		out[gameID] = append(out[gameID], LocalizedTag{Key: key, Names: map[string]string{lang: name}})
	}
	return out, rows.Err()
}

// GameTagsFor returns localized tags for a game, falling back to manual tags
// parsed from the legacy tags string for games that have never been localized.
func (s *Store) GameTagsFor(g Game) ([]LocalizedTag, error) {
	tags, err := s.GetGameTags(g.ID)
	if err != nil {
		return nil, err
	}
	if len(tags) > 0 {
		return tags, nil
	}
	return legacyLocalizedTags(g.Tags), nil
}

func prepareGameSourcePage(page gamemeta.Page) (gamemeta.Page, string, error) {
	page = gamemeta.SanitizePage(page)
	if page.Source == "" || page.SourceKey == "" && page.SourceURL == "" {
		return page, "", errors.New("empty source page")
	}
	content, err := json.Marshal(page)
	if err != nil {
		return page, "", err
	}
	return page, string(content), nil
}

func upsertGameSourcePageTx(tx *sql.Tx, gameID int64, page gamemeta.Page, content string) error {
	ts := now()
	_, err := tx.Exec(`INSERT INTO game_source_pages(game_id,source,source_key,source_url,content,fetched_at,updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(game_id) DO UPDATE SET source=excluded.source, source_key=excluded.source_key,
			source_url=excluded.source_url, content=excluded.content, fetched_at=excluded.fetched_at, updated_at=excluded.updated_at`,
		gameID, page.Source, page.SourceKey, page.SourceURL, content, page.FetchedAt, ts)
	return err
}

func clearGameSourcePageTx(tx *sql.Tx, gameID int64) error {
	_, err := tx.Exec(`DELETE FROM game_source_pages WHERE game_id=?`, gameID)
	return err
}

// SaveGameSourcePage stores a normalized multi-language catalog page snapshot.
func (s *Store) SaveGameSourcePage(gameID int64, page gamemeta.Page) error {
	page, content, err := prepareGameSourcePage(page)
	if err != nil {
		return err
	}
	err = s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, gameID); err != nil {
			return err
		}
		return upsertGameSourcePageTx(tx, gameID, page, content)
	})
	if err != nil {
		return err
	}
	s.invalidateGameCache()
	return nil
}

func (s *Store) ClearGameSourcePage(gameID int64) error {
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, gameID); err != nil {
			return err
		}
		return clearGameSourcePageTx(tx, gameID)
	})
	if err != nil {
		return err
	}
	s.invalidateGameCache()
	return nil
}

// GameAdminMetadataUpdate bundles the metadata/tag/source-page parts of an
// admin game edit so they commit or roll back together.
type GameAdminMetadataUpdate struct {
	Metadata        GameMetadataUpdate
	ReplaceTags     bool
	Tags            []LocalizedTag
	ClearSourcePage bool
	SourcePage      *gamemeta.Page
}

// UpdateGameAdminMetadata applies an admin metadata edit atomically.
func (s *Store) UpdateGameAdminMetadata(gameID int64, up GameAdminMetadataUpdate) error {
	var cleanTags []LocalizedTag
	if up.ReplaceTags {
		cleanTags = sanitizeGameLocalizedTags(up.Tags)
	}
	var page gamemeta.Page
	var pageContent string
	if up.SourcePage != nil {
		prepared, content, err := prepareGameSourcePage(*up.SourcePage)
		if err != nil {
			return err
		}
		page, pageContent = prepared, content
	}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockGameTx(tx, gameID); err != nil {
			return err
		}
		if err := updateGameMetadataTx(tx, gameID, up.Metadata); err != nil {
			return err
		}
		if up.ReplaceTags {
			if err := insertGameTagsTx(tx, gameID, cleanTags); err != nil {
				return err
			}
		}
		if up.ClearSourcePage {
			if err := clearGameSourcePageTx(tx, gameID); err != nil {
				return err
			}
		} else if up.SourcePage != nil {
			if err := upsertGameSourcePageTx(tx, gameID, page, pageContent); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.invalidateGameCache()
	return nil
}

// GetGameSourcePage returns the stored catalog page snapshot, if any.
func (s *Store) GetGameSourcePage(gameID int64) (*gamemeta.Page, bool, error) {
	var content string
	err := s.rdb().QueryRow(`SELECT content FROM game_source_pages WHERE game_id=?`, gameID).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var page gamemeta.Page
	if err := json.Unmarshal([]byte(content), &page); err != nil {
		return nil, false, nil
	}
	return &page, true, nil
}
