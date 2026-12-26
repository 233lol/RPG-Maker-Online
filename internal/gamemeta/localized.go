package gamemeta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	LangJaJP = "ja-JP"
	LangEnUS = "en-US"
	LangZhCN = "zh-CN"
	LangZhTW = "zh-TW"
	LangKoKR = "ko-KR"

	maxPageDescriptionBytes = 20000
	maxPageInfoFields       = 80
	maxPageInfoKeyBytes     = 120
	maxPageInfoValueBytes   = 2000
	maxPageImages           = 40
	maxPageSections         = 30
	maxPageSectionTextBytes = 20000
	maxPageLinks            = 20
	maxLocalizedTags        = 20
	maxTagNameBytes         = 120
)

// Tag is a language-neutral tag identity with localized display names keyed
// by BCP-47 language code. Tags from DLsite share the same Key across all
// languages so filtering/clicking works regardless of the active UI language.
type Tag struct {
	Key   string            `json:"key"`
	Names map[string]string `json:"names"`
}

// InfoField is one product-information row (dt/dd) from a catalog page.
type InfoField struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ContentLink is a clickable link found in a catalog page content section.
type ContentLink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// ContentBlock is one ordered text or image block inside a content section.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
}

// ContentSection preserves one ordered content block from the catalog page
// (headline, body text, images and links) so no content after the initial
// description is lost.
type ContentSection struct {
	Heading string         `json:"heading,omitempty"`
	Text    string         `json:"text,omitempty"`
	Images  []string       `json:"images,omitempty"`
	Links   []ContentLink  `json:"links,omitempty"`
	Blocks  []ContentBlock `json:"blocks,omitempty"`
}

// LanguageContent is the localized snapshot of a catalog page for one
// language.
type LanguageContent struct {
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Developer   string           `json:"developer"`
	Publisher   string           `json:"publisher"`
	ReleaseDate string           `json:"release_date"`
	Tags        []string         `json:"tags,omitempty"`
	Info        []InfoField      `json:"info,omitempty"`
	Images      []string         `json:"images,omitempty"`
	Sections    []ContentSection `json:"sections,omitempty"`
}

// Page is a multi-language snapshot of a game's catalog page (currently
// DLsite). Every supported language is stored so the UI can render the page in
// the viewer's current language without losing the other translations.
type Page struct {
	Source    string                     `json:"source"`
	SourceKey string                     `json:"source_key"`
	SourceURL string                     `json:"source_url"`
	FetchedAt int64                      `json:"fetched_at"`
	Tags      []Tag                      `json:"tags,omitempty"`
	Languages map[string]LanguageContent `json:"languages"`
}

type dlsiteLocale struct {
	Query  string
	Lang   string
	Accept string
}

var dlsiteLocales = []dlsiteLocale{
	{Query: "zh_CN", Lang: LangZhCN, Accept: "zh-CN,zh;q=0.9,ja;q=0.8,en;q=0.7"},
	{Query: "ja_JP", Lang: LangJaJP, Accept: "ja,en;q=0.8,zh;q=0.6"},
	{Query: "en_US", Lang: LangEnUS, Accept: "en-US,en;q=0.9,ja;q=0.7,zh;q=0.5"},
	{Query: "zh_TW", Lang: LangZhTW, Accept: "zh-TW,zh;q=0.9,ja;q=0.7,en;q=0.5"},
	{Query: "ko_KR", Lang: LangKoKR, Accept: "ko,en;q=0.8,ja;q=0.7,zh;q=0.5"},
}

var dlsiteLangOrder = []string{LangJaJP, LangEnUS, LangZhCN, LangZhTW, LangKoKR}

var (
	dlTagLocalePreference = []string{LangJaJP, LangEnUS, LangZhCN, LangZhTW, LangKoKR}
	dlPrimaryPreference   = []string{LangZhCN, LangJaJP, LangEnUS, LangZhTW, LangKoKR}

	dtDDRe      = regexp.MustCompile(`(?is)<dt[^>]*>(.*?)</dt>\s*<dd[^>]*>(.*?)</dd>`)
	dlAnchorRe  = regexp.MustCompile(`(?is)<a([^>]*)>(.*?)</a>`)
	hrefAttrRe  = regexp.MustCompile(`(?i)\bhref\s*=\s*["']([^"']*)["']`)
	metaTagRe   = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	metaAttrRe  = regexp.MustCompile(`(?i)([a-zA-Z_-]+)\s*=\s*["']([^"']*)["']`)
	divTokenRe  = regexp.MustCompile(`(?is)<(/?)div\b[^>]*>`)
	dlSectionRe = regexp.MustCompile(`(?is)<section[^>]*class=["'][^"']*c-productContent\b[^"']*["'][^>]*>(.*?)</section>`)
	dlHeadingRe = regexp.MustCompile(`(?is)<h[1-6]\b[^>]*class=["'][^"']*headline__title[^"']*["'][^>]*>(.*?)</h[1-6]>`)
	dlTextDivRe = regexp.MustCompile(`(?is)<div\b[^>]*class=["'][^"']*c-productContent__text[^"']*["'][^>]*>`)
	dlImgRe     = regexp.MustCompile(`(?is)<img\b[^>]*>`)
	dlSourceRe  = regexp.MustCompile(`(?is)<source\b[^>]*>`)
)

type dlInfoRow struct {
	Key   string
	Value string
	RawDD string
}

type dlTagEntry struct {
	Name     string
	Category string
	StableID string
}

type dlParsedPage struct {
	Content LanguageContent
	Tags    []dlTagEntry
}

// fetchDLsiteLocalized downloads the DLsite product page in every supported
// locale in parallel, merges localized tags and stores all language snapshots.
// Individual locale failures are tolerated as long as at least one page works.
func (f *Fetcher) fetchDLsiteLocalized(ctx context.Context, client *http.Client, id, target string) (Result, error) {
	type localeResult struct {
		lang   string
		parsed *dlParsedPage
		err    error
	}
	results := make([]localeResult, len(dlsiteLocales))
	var wg sync.WaitGroup
	for i, loc := range dlsiteLocales {
		wg.Add(1)
		go func(i int, loc dlsiteLocale) {
			defer wg.Done()
			body, err := fetchDLsiteHTML(ctx, client, target, loc)
			if err != nil {
				results[i].err = err
				return
			}
			parsed, err := parseDLsitePage(body, target, loc.Lang)
			if err != nil {
				results[i].err = err
				return
			}
			results[i] = localeResult{lang: loc.Lang, parsed: parsed}
		}(i, loc)
	}
	wg.Wait()

	pages := map[string]*dlParsedPage{}
	var lastErr error
	for _, res := range results {
		if res.parsed != nil {
			pages[res.lang] = res.parsed
		} else if res.err != nil {
			lastErr = res.err
		}
	}
	if len(pages) == 0 {
		if lastErr == nil {
			lastErr = ErrParseFailed
		}
		return Result{}, lastErr
	}
	return buildDLsiteResult(pages, id, target, time.Now().Unix()), nil
}

func fetchDLsiteHTML(ctx context.Context, client *http.Client, target string, loc dlsiteLocale) ([]byte, error) {
	reqURL := target
	if u, err := url.Parse(target); err == nil {
		q := u.Query()
		q.Set("locale", loc.Query)
		u.RawQuery = q.Encode()
		reqURL = u.String()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", dlsiteUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", loc.Accept)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("dlsite returned HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func parseDLsite(body []byte, id, target string) (Result, error) {
	lang := dlLangFromTarget(target)
	parsed, err := parseDLsitePage(body, target, lang)
	if err != nil {
		return Result{}, err
	}
	return buildDLsiteResult(map[string]*dlParsedPage{lang: parsed}, id, target, time.Now().Unix()), nil
}

func dlLangFromTarget(target string) string {
	u, err := url.Parse(target)
	if err != nil {
		return LangJaJP
	}
	switch strings.ToLower(strings.TrimSpace(u.Query().Get("locale"))) {
	case "zh_cn", "zh-cn", "zh":
		return LangZhCN
	case "zh_tw", "zh-tw":
		return LangZhTW
	case "en_us", "en-us", "en":
		return LangEnUS
	case "ko_kr", "ko-kr", "ko":
		return LangKoKR
	default:
		return LangJaJP
	}
}

func parseDLsitePage(body []byte, target, lang string) (*dlParsedPage, error) {
	var product dlsiteProductLD
	for _, m := range ldJSONRe.FindAllSubmatch(body, -1) {
		if len(m) < 2 {
			continue
		}
		var ld dlsiteProductLD
		if err := json.Unmarshal(m[1], &ld); err != nil {
			continue
		}
		if strings.Contains(string(ld.Type), "Product") && strings.TrimSpace(ld.Name) != "" {
			product = ld
			break
		}
	}
	title := cleanInline(product.Name)
	if title == "" {
		return nil, ErrParseFailed
	}
	sections := parseDLsiteSections(body, target)
	description := ""
	for _, section := range sections {
		if section.Text != "" {
			description = section.Text
			break
		}
	}
	if description == "" {
		if inner, ok := extractDivByClass(body, "c-productContent__text"); ok {
			description = cleanHTMLFragment(inner)
		}
	}
	if description == "" {
		description = normalizeText(product.Description)
	}
	rows := parseDLsiteInfoRows(body)
	brand := cleanInline(product.Brand.Name)
	if brand == "" {
		brand = findDLsiteInfo(rows, "サークル名", "ブランド", "サークル", "社团名", "社團名", "Circle", "Brand", "Developer", "制作厂商", "製作廠商")
	}
	release := normalizeDate(findDLsiteInfo(rows, "販売日", "配信開始日", "発売日", "販売開始日", "发售日", "發售日", "Release date", "Sale date", "Release Date", "発売日"))
	tagEntries := parseDLsiteTags(rows)
	tagNames := make([]string, 0, len(tagEntries))
	for _, t := range tagEntries {
		tagNames = append(tagNames, t.Name)
	}
	images := extractDLsiteImages(body, product, target)
	imageSeen := map[string]bool{}
	for _, img := range images {
		imageSeen[img] = true
	}
	for _, section := range sections {
		for _, img := range section.Images {
			if img == "" || imageSeen[img] {
				continue
			}
			imageSeen[img] = true
			images = append(images, img)
			if len(images) >= maxPageImages {
				break
			}
		}
		if len(images) >= maxPageImages {
			break
		}
	}
	content := LanguageContent{
		Title:       truncateBytes(title, 200),
		Description: truncateBytes(description, maxPageDescriptionBytes),
		Developer:   truncateBytes(brand, maxPersonBytes),
		Publisher:   "",
		ReleaseDate: truncateBytes(release, maxDateBytes),
		Tags:        truncateTagNames(tagNames),
		Info:        buildDLsiteInfoFields(rows),
		Images:      images,
		Sections:    sections,
	}
	_ = lang
	return &dlParsedPage{Content: content, Tags: tagEntries}, nil
}

func parseDLsiteInfoRows(body []byte) []dlInfoRow {
	matches := dtDDRe.FindAllSubmatch(body, -1)
	rows := make([]dlInfoRow, 0, len(matches))
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		key := cleanHTMLInline(string(m[1]))
		if key == "" {
			continue
		}
		rawDD := string(m[2])
		value := cleanHTMLInline(rawDD)
		rows = append(rows, dlInfoRow{Key: key, Value: value, RawDD: rawDD})
		if len(rows) >= maxPageInfoFields {
			break
		}
	}
	return rows
}

func buildDLsiteInfoFields(rows []dlInfoRow) []InfoField {
	out := make([]InfoField, 0, len(rows))
	for _, row := range rows {
		key := truncateBytes(cleanInline(row.Key), maxPageInfoKeyBytes)
		value := truncateBytes(normalizeText(row.Value), maxPageInfoValueBytes)
		if key == "" && value == "" {
			continue
		}
		out = append(out, InfoField{Key: key, Value: value})
		if len(out) >= maxPageInfoFields {
			break
		}
	}
	return out
}

func findDLsiteInfo(rows []dlInfoRow, keys ...string) string {
	wanted := make(map[string]bool, len(keys))
	for _, k := range keys {
		wanted[strings.ToLower(strings.TrimSpace(k))] = true
	}
	for _, row := range rows {
		if wanted[strings.ToLower(strings.TrimSpace(row.Key))] {
			if v := cleanInline(row.Value); v != "" {
				return v
			}
		}
	}
	return ""
}

func dlsiteTagCategory(key string) string {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "ジャンル", "分类", "分類", "类型", "類別", "genre", "genres", "类别":
		return "genre"
	case "作品形式", "作品类型", "作品類型", "work type", "worktype", "product type", "type":
		return "work_type"
	case "タグ", "标签", "標籤", "tags", "tag":
		return "tag"
	default:
		return ""
	}
}

func parseDLsiteTags(rows []dlInfoRow) []dlTagEntry {
	var out []dlTagEntry
	for _, row := range rows {
		category := dlsiteTagCategory(row.Key)
		if category == "" {
			continue
		}
		added := 0
		for _, m := range dlAnchorRe.FindAllStringSubmatch(row.RawDD, -1) {
			if len(m) < 3 {
				continue
			}
			name := cleanTag(cleanHTMLInline(m[2]))
			if name == "" {
				continue
			}
			href := ""
			if hm := hrefAttrRe.FindStringSubmatch(m[1]); len(hm) >= 2 {
				href = hm[1]
			}
			out = append(out, dlTagEntry{Name: name, Category: category, StableID: dlsiteStableTagID(href)})
			added++
		}
		if added == 0 {
			for _, name := range strings.Fields(cleanHTMLInline(row.Value)) {
				if cleaned := cleanTag(name); cleaned != "" {
					out = append(out, dlTagEntry{Name: cleaned, Category: category})
					added++
				}
			}
		}
		if added == 0 {
			continue
		}
	}
	return out
}

func dlsiteStableTagID(href string) string {
	href = strings.TrimSpace(htmlUnescape(href))
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(u.Path)
	if p == "" {
		return ""
	}
	lower := strings.ToLower(p)
	if idx := strings.Index(lower, "=/"); idx >= 0 {
		p = p[idx+2:]
	} else {
		p = strings.TrimPrefix(p, "/")
	}
	p = strings.TrimSuffix(strings.TrimSuffix(p, "/"), ".html")
	p = strings.ToLower(strings.Trim(p, "/"))
	if p == "" {
		return ""
	}
	return p
}

func buildDLsiteResult(pages map[string]*dlParsedPage, id, target string, fetchedAt int64) Result {
	tags := correlateDLsiteTags(pages)
	primaryLang := pickDLsiteLang(pages, dlPrimaryPreference)
	primary := pages[primaryLang]
	if primary == nil {
		for _, page := range pages {
			primary = page
			break
		}
	}
	primaryTags := make([]string, 0, len(tags))
	for _, tag := range tags {
		if name := localizedTagName(tag, primaryLang); name != "" {
			primaryTags = append(primaryTags, name)
		}
	}
	if len(primaryTags) == 0 && primary != nil {
		primaryTags = append(primaryTags, primary.Content.Tags...)
	}
	primaryTags = sanitizeTags(primaryTags)

	languages := make(map[string]LanguageContent, len(pages))
	for lang, page := range pages {
		content := page.Content
		content.Tags = localizedTagNames(tags, lang)
		if len(content.Tags) == 0 {
			content.Tags = truncateTagNames(page.Content.Tags)
		}
		languages[lang] = content
	}
	page := &Page{
		Source:    "dlsite",
		SourceKey: id,
		SourceURL: truncateBytes(target, maxSourceURLBytes),
		FetchedAt: fetchedAt,
		Tags:      tags,
		Languages: languages,
	}

	res := Result{
		Source:        "dlsite",
		SourceURL:     truncateBytes(target, maxSourceURLBytes),
		Tags:          primaryTags,
		LocalizedTags: tags,
		Page:          page,
	}
	if primary != nil {
		res.Title = truncateBytes(cleanInline(primary.Content.Title), maxTitleBytes)
		res.Description = truncateBytes(normalizeText(primary.Content.Description), maxDescriptionBytes)
		res.Developer = truncateBytes(cleanInline(primary.Content.Developer), maxPersonBytes)
		res.Publisher = truncateBytes(cleanInline(primary.Content.Publisher), maxPersonBytes)
		res.ReleaseDate = truncateBytes(cleanInline(primary.Content.ReleaseDate), maxDateBytes)
	}
	return res
}

func pickDLsiteLang(pages map[string]*dlParsedPage, preference []string) string {
	for _, lang := range preference {
		if pages[lang] != nil {
			return lang
		}
	}
	keys := make([]string, 0, len(pages))
	for lang := range pages {
		keys = append(keys, lang)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

type dlTagGroup struct {
	names map[string]string
}

func correlateDLsiteTags(pages map[string]*dlParsedPage) []Tag {
	langs := orderedDLsiteLangs(pages)
	categories := []string{"genre", "work_type", "tag"}
	type groupEntry struct {
		key   string
		group *dlTagGroup
	}
	groupsByID := map[string]*dlTagGroup{}
	order := []groupEntry{}

	getGroup := func(groupKey string) *dlTagGroup {
		if g, ok := groupsByID[groupKey]; ok {
			return g
		}
		g := &dlTagGroup{names: map[string]string{}}
		groupsByID[groupKey] = g
		order = append(order, groupEntry{key: groupKey, group: g})
		return g
	}

	for _, cat := range categories {
		perLang := make(map[string][]dlTagEntry, len(langs))
		maxLen := 0
		for _, lang := range langs {
			page := pages[lang]
			if page == nil {
				continue
			}
			var list []dlTagEntry
			for _, entry := range page.Tags {
				if entry.Category == cat {
					list = append(list, entry)
				}
			}
			perLang[lang] = list
			if len(list) > maxLen {
				maxLen = len(list)
			}
		}
		if maxLen == 0 {
			continue
		}
		posStable := make([]string, maxLen)
		for _, lang := range langs {
			for i, entry := range perLang[lang] {
				if i < maxLen && entry.StableID != "" && posStable[i] == "" {
					posStable[i] = entry.StableID
				}
			}
		}
		for i := 0; i < maxLen; i++ {
			for _, lang := range langs {
				list := perLang[lang]
				if i >= len(list) {
					continue
				}
				entry := list[i]
				stable := entry.StableID
				if stable == "" {
					stable = posStable[i]
				}
				groupKey := ""
				if stable != "" {
					groupKey = "s:" + cat + ":" + stable
				} else {
					groupKey = "p:" + cat + ":" + strconv.Itoa(i)
				}
				g := getGroup(groupKey)
				if name := cleanTag(entry.Name); name != "" {
					if _, exists := g.names[lang]; !exists {
						g.names[lang] = name
					}
				}
			}
		}
	}

	out := make([]Tag, 0, len(order))
	byKey := map[string]int{}
	for _, item := range order {
		names := map[string]string{}
		for lang, name := range item.group.names {
			name = truncateBytes(cleanTag(name), maxTagNameBytes)
			if name != "" {
				names[lang] = name
			}
		}
		if len(names) == 0 {
			continue
		}
		canonicalLang := pickTagLang(names, dlTagLocalePreference)
		canonical := names[canonicalLang]
		key := normalizeTagKey(canonical)
		if key == "" {
			continue
		}
		if idx, ok := byKey[key]; ok {
			for lang, name := range names {
				if _, exists := out[idx].Names[lang]; !exists {
					out[idx].Names[lang] = name
				}
			}
			continue
		}
		if len(out) >= maxLocalizedTags {
			continue
		}
		byKey[key] = len(out)
		out = append(out, Tag{Key: key, Names: names})
	}
	return out
}

func orderedDLsiteLangs(pages map[string]*dlParsedPage) []string {
	var out []string
	seen := map[string]bool{}
	for _, lang := range dlsiteLangOrder {
		if pages[lang] != nil {
			out = append(out, lang)
			seen[lang] = true
		}
	}
	var extra []string
	for lang := range pages {
		if !seen[lang] {
			extra = append(extra, lang)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func pickTagLang(names map[string]string, preference []string) string {
	for _, lang := range preference {
		if name := strings.TrimSpace(names[lang]); name != "" {
			return lang
		}
	}
	keys := make([]string, 0, len(names))
	for lang := range names {
		keys = append(keys, lang)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

func localizedTagName(tag Tag, lang string) string {
	if lang != "" {
		if name := strings.TrimSpace(tag.Names[lang]); name != "" {
			return name
		}
	}
	return tag.Names[pickTagLang(tag.Names, dlTagLocalePreference)]
}

func localizedTagNames(tags []Tag, lang string) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if name := localizedTagName(tag, lang); name != "" {
			out = append(out, name)
		}
	}
	return truncateTagNames(out)
}

func normalizeTagKey(s string) string {
	s = cleanTag(s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func truncateTagNames(names []string) []string {
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, raw := range names {
		name := truncateBytes(cleanTag(cleanInline(raw)), maxTagNameBytes)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
		if len(out) >= maxLocalizedTags {
			break
		}
	}
	return out
}

func extractDivByClass(body []byte, className string) (string, bool) {
	src := string(body)
	needle := regexp.MustCompile(`(?is)<div\b[^>]*class\s*=\s*["'][^"']*` + regexp.QuoteMeta(className) + `[^"']*["'][^>]*>`)
	loc := needle.FindStringIndex(src)
	if loc == nil {
		return "", false
	}
	start := loc[1]
	depth := 1
	for _, m := range divTokenRe.FindAllStringSubmatchIndex(src[start:], -1) {
		if len(m) < 4 {
			continue
		}
		closing := src[start+m[2]:start+m[3]] == "/"
		if closing {
			depth--
			if depth == 0 {
				return src[start : start+m[0]], true
			}
		} else {
			depth++
		}
	}
	return "", false
}

func parseDLsiteSections(body []byte, target string) []ContentSection {
	var sections []ContentSection
	for _, match := range dlSectionRe.FindAllSubmatch(body, -1) {
		if len(match) < 2 {
			continue
		}
		sectionHTML := string(match[1])
		heading := ""
		if hm := dlHeadingRe.FindStringSubmatch(sectionHTML); len(hm) >= 2 {
			heading = cleanHTMLInline(hm[1])
		}
		var textParts []string
		for _, inner := range extractAllTextDivs(sectionHTML) {
			if text := cleanHTMLFragment(inner); text != "" {
				textParts = append(textParts, text)
			}
		}
		text := normalizeText(strings.Join(textParts, "\n"))
		images := extractSectionImages(sectionHTML, target)
		links := extractSectionLinks(sectionHTML, target)
		blocks := parseDLsiteSectionBlocks(sectionHTML, target)
		if heading == "" && text == "" && len(images) == 0 && len(links) == 0 && len(blocks) == 0 {
			continue
		}
		if text != "" {
			text = truncateBytes(text, maxPageSectionTextBytes)
		}
		heading = truncateBytes(heading, 300)
		sections = append(sections, ContentSection{Heading: heading, Text: text, Images: images, Links: links, Blocks: blocks})
		if len(sections) >= maxPageSections {
			break
		}
	}
	return sections
}

func parseDLsiteSectionBlocks(sectionHTML, target string) []ContentBlock {
	base, _ := url.Parse(target)
	type blockEvent struct {
		pos   int
		end   int
		block ContentBlock
	}
	var events []blockEvent
	type textRange struct{ start, end int }
	var textRanges []textRange
	pos := 0
	for pos < len(sectionHTML) {
		loc := dlTextDivRe.FindStringIndex(sectionHTML[pos:])
		if loc == nil {
			break
		}
		openStart := pos + loc[0]
		start := pos + loc[1]
		depth := 1
		end := -1
		next := len(sectionHTML)
		for _, m := range divTokenRe.FindAllStringSubmatchIndex(sectionHTML[start:], -1) {
			if len(m) < 4 {
				continue
			}
			closing := sectionHTML[start+m[2]:start+m[3]] == "/"
			if closing {
				depth--
				if depth == 0 {
					end = start + m[0]
					next = start + m[1]
					break
				}
			} else {
				depth++
			}
		}
		if end < 0 {
			break
		}
		if text := cleanHTMLFragment(sectionHTML[start:end]); text != "" {
			events = append(events, blockEvent{
				pos:   openStart,
				end:   next,
				block: ContentBlock{Type: "text", Text: truncateBytes(text, maxPageSectionTextBytes)},
			})
		}
		textRanges = append(textRanges, textRange{start: openStart, end: next})
		pos = next
	}
	for _, loc := range dlImgRe.FindAllStringIndex(sectionHTML, -1) {
		inText := false
		for _, r := range textRanges {
			if loc[0] >= r.start && loc[0] < r.end {
				inText = true
				break
			}
		}
		if inText {
			continue
		}
		tag := sectionHTML[loc[0]:loc[1]]
		attrs := tagAttributes(tag)
		raw := ""
		for _, key := range []string{"src", "data-src", "data-original", "data-lazy-src"} {
			if v := strings.TrimSpace(attrs[key]); v != "" {
				raw = v
				break
			}
		}
		imgURL := resolveDLsiteURL(raw, base)
		if imgURL == "" {
			continue
		}
		events = append(events, blockEvent{
			pos:   loc[0],
			end:   loc[1],
			block: ContentBlock{Type: "image", URL: imgURL},
		})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].pos < events[j].pos })
	out := make([]ContentBlock, 0, len(events))
	seenImages := map[string]bool{}
	for _, ev := range events {
		if ev.block.Type == "image" {
			if seenImages[ev.block.URL] {
				continue
			}
			seenImages[ev.block.URL] = true
		}
		out = append(out, ev.block)
		if len(out) >= 200 {
			break
		}
	}
	return out
}

func extractAllTextDivs(src string) []string {
	var out []string
	pos := 0
	for pos < len(src) {
		loc := dlTextDivRe.FindStringIndex(src[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[1]
		depth := 1
		end := -1
		next := len(src)
		for _, m := range divTokenRe.FindAllStringSubmatchIndex(src[start:], -1) {
			if len(m) < 4 {
				continue
			}
			closing := src[start+m[2]:start+m[3]] == "/"
			if closing {
				depth--
				if depth == 0 {
					end = start + m[0]
					next = start + m[1]
					break
				}
			} else {
				depth++
			}
		}
		if end < 0 {
			break
		}
		out = append(out, src[start:end])
		pos = next
	}
	return out
}

func extractSectionImages(sectionHTML, target string) []string {
	base, _ := url.Parse(target)
	var raw []string
	for _, tag := range dlImgRe.FindAllString(sectionHTML, -1) {
		attrs := tagAttributes(tag)
		for _, key := range []string{"src", "data-src", "data-original", "data-lazy-src"} {
			if v := strings.TrimSpace(attrs[key]); v != "" {
				raw = append(raw, v)
				break
			}
		}
	}
	for _, tag := range dlSourceRe.FindAllString(sectionHTML, -1) {
		attrs := tagAttributes(tag)
		srcset := strings.TrimSpace(attrs["srcset"])
		if srcset == "" {
			continue
		}
		first := strings.TrimSpace(strings.Split(strings.Split(srcset, ",")[0], " ")[0])
		if first != "" {
			raw = append(raw, first)
		}
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		resolved := resolveDLsiteURL(item, base)
		if resolved == "" || seen[resolved] {
			continue
		}
		seen[resolved] = true
		out = append(out, resolved)
		if len(out) >= maxPageImages {
			break
		}
	}
	return out
}

func extractSectionLinks(sectionHTML, target string) []ContentLink {
	base, _ := url.Parse(target)
	var out []ContentLink
	seen := map[string]bool{}
	for _, m := range dlAnchorRe.FindAllStringSubmatch(sectionHTML, -1) {
		if len(m) < 3 {
			continue
		}
		attrs := tagAttributes(m[1])
		href := strings.TrimSpace(htmlUnescape(attrs["href"]))
		if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.HasPrefix(strings.ToLower(href), "data:") {
			continue
		}
		u := resolveDLsiteURL(href, base)
		if u == "" {
			continue
		}
		lower := strings.ToLower(strings.Trim(u, "/"))
		if strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".gif") || strings.HasSuffix(lower, ".webp") {
			continue
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		text := cleanHTMLInline(m[2])
		if text == "" {
			text = u
		}
		out = append(out, ContentLink{Text: truncateBytes(text, 200), URL: truncateBytes(u, maxSourceURLBytes)})
		if len(out) >= maxPageLinks {
			break
		}
	}
	return out
}

func tagAttributes(tag string) map[string]string {
	attrs := map[string]string{}
	for _, m := range metaAttrRe.FindAllStringSubmatch(tag, -1) {
		if len(m) >= 3 {
			attrs[strings.ToLower(m[1])] = htmlUnescape(m[2])
		}
	}
	return attrs
}

func resolveDLsiteURL(raw string, base *url.URL) string {
	raw = strings.TrimSpace(htmlUnescape(raw))
	if raw == "" {
		return ""
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if base != nil {
		ref = base.ResolveReference(ref)
	}
	if ref.Scheme != "http" && ref.Scheme != "https" {
		return ""
	}
	if ref.Host == "" {
		return ""
	}
	return truncateBytes(ref.String(), maxSourceURLBytes)
}

func extractDLsiteImages(body []byte, product dlsiteProductLD, target string) []string {
	var raw []string
	raw = append(raw, decodeImageValues(product.Image)...)
	for _, tag := range metaTagRe.FindAllString(string(body), -1) {
		attrs := map[string]string{}
		for _, m := range metaAttrRe.FindAllStringSubmatch(tag, -1) {
			if len(m) >= 3 {
				attrs[strings.ToLower(m[1])] = htmlUnescape(m[2])
			}
		}
		key := strings.ToLower(attrs["property"])
		if key == "" {
			key = strings.ToLower(attrs["name"])
		}
		switch key {
		case "og:image", "twitter:image", "twitter:image:src":
			if v := strings.TrimSpace(attrs["content"]); v != "" {
				raw = append(raw, v)
			}
		}
	}
	base, _ := url.Parse(target)
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		item = strings.TrimSpace(htmlUnescape(item))
		if item == "" {
			continue
		}
		ref, err := url.Parse(item)
		if err != nil {
			continue
		}
		if base != nil {
			ref = base.ResolveReference(ref)
		}
		if ref.Scheme != "http" && ref.Scheme != "https" {
			continue
		}
		if ref.Host == "" {
			continue
		}
		u := truncateBytes(ref.String(), maxSourceURLBytes)
		if seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
		if len(out) >= maxPageImages {
			break
		}
	}
	return out
}

func decodeImageValues(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		var out []string
		for _, item := range arr {
			out = append(out, decodeImageValues(item)...)
		}
		return out
	}
	var obj struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.URL != "" {
		return []string{obj.URL}
	}
	return nil
}

func htmlUnescape(s string) string {
	return htmlUnescapeString(s)
}

// htmlUnescapeString is kept separate to make testing/replacements easy.
func htmlUnescapeString(s string) string {
	return strings.NewReplacer("&amp;", "&", "&#38;", "&", "&quot;", `"`, "&#34;", `"`, "&#39;", "'", "&lt;", "<", "&gt;", ">").Replace(s)
}

func cleanLangKey(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "_", "-"))
	if len(s) > 24 {
		s = s[:24]
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SanitizePage normalizes a page snapshot received from storage or clients,
// bounding sizes and validating URLs so it is safe to persist and render.
func SanitizePage(p Page) Page {
	out := Page{
		Source:    strings.ToLower(strings.TrimSpace(p.Source)),
		SourceKey: truncateBytes(cleanInline(p.SourceKey), 80),
		SourceURL: truncateBytes(strings.TrimSpace(p.SourceURL), maxSourceURLBytes),
		FetchedAt: p.FetchedAt,
		Tags:      sanitizeLocalizedTagList(p.Tags),
		Languages: map[string]LanguageContent{},
	}
	if out.Source == "" {
		out.Source = "dlsite"
	}
	for rawLang, content := range p.Languages {
		lang := cleanLangKey(rawLang)
		if lang == "" || len(out.Languages) >= 12 {
			continue
		}
		clean := LanguageContent{
			Title:       truncateBytes(cleanInline(content.Title), 200),
			Description: truncateBytes(normalizeText(content.Description), maxPageDescriptionBytes),
			Developer:   truncateBytes(cleanInline(content.Developer), maxPersonBytes),
			Publisher:   truncateBytes(cleanInline(content.Publisher), maxPersonBytes),
			ReleaseDate: truncateBytes(cleanInline(content.ReleaseDate), maxDateBytes),
			Tags:        truncateTagNames(content.Tags),
		}
		for _, field := range content.Info {
			key := truncateBytes(cleanInline(field.Key), maxPageInfoKeyBytes)
			value := truncateBytes(normalizeText(field.Value), maxPageInfoValueBytes)
			if key == "" && value == "" {
				continue
			}
			clean.Info = append(clean.Info, InfoField{Key: key, Value: value})
			if len(clean.Info) >= maxPageInfoFields {
				break
			}
		}
		seenImages := map[string]bool{}
		for _, img := range content.Images {
			img = truncateBytes(strings.TrimSpace(img), maxSourceURLBytes)
			if img == "" || seenImages[img] || !validPageImageURL(img) {
				continue
			}
			seenImages[img] = true
			clean.Images = append(clean.Images, img)
			if len(clean.Images) >= maxPageImages {
				break
			}
		}
		for _, section := range content.Sections {
			if len(clean.Sections) >= maxPageSections {
				break
			}
			sc := ContentSection{
				Heading: truncateBytes(cleanInline(section.Heading), 300),
				Text:    truncateBytes(normalizeText(section.Text), maxPageSectionTextBytes),
			}
			seenSectionImages := map[string]bool{}
			for _, img := range section.Images {
				img = truncateBytes(strings.TrimSpace(img), maxSourceURLBytes)
				if img == "" || seenSectionImages[img] || !validPageImageURL(img) {
					continue
				}
				seenSectionImages[img] = true
				sc.Images = append(sc.Images, img)
				if !seenImages[img] && len(clean.Images) < maxPageImages {
					seenImages[img] = true
					clean.Images = append(clean.Images, img)
				}
				if len(sc.Images) >= maxPageImages {
					break
				}
			}
			seenLinks := map[string]bool{}
			for _, link := range section.Links {
				text := truncateBytes(cleanInline(link.Text), 200)
				linkURL := truncateBytes(strings.TrimSpace(link.URL), maxSourceURLBytes)
				if linkURL == "" || seenLinks[linkURL] || !validPageImageURL(linkURL) {
					continue
				}
				seenLinks[linkURL] = true
				if text == "" {
					text = linkURL
				}
				sc.Links = append(sc.Links, ContentLink{Text: text, URL: linkURL})
				if len(sc.Links) >= maxPageLinks {
					break
				}
			}
			seenBlockImages := map[string]bool{}
			for _, block := range section.Blocks {
				if len(sc.Blocks) >= 200 {
					break
				}
				switch strings.ToLower(strings.TrimSpace(block.Type)) {
				case "text":
					text := truncateBytes(normalizeText(block.Text), maxPageSectionTextBytes)
					if text == "" {
						continue
					}
					sc.Blocks = append(sc.Blocks, ContentBlock{Type: "text", Text: text})
				case "image":
					img := truncateBytes(strings.TrimSpace(block.URL), maxSourceURLBytes)
					if img == "" || seenBlockImages[img] || !validPageImageURL(img) {
						continue
					}
					seenBlockImages[img] = true
					sc.Blocks = append(sc.Blocks, ContentBlock{Type: "image", URL: img})
					if !seenImages[img] && len(clean.Images) < maxPageImages {
						seenImages[img] = true
						clean.Images = append(clean.Images, img)
					}
				}
			}
			if sc.Heading == "" && sc.Text == "" && len(sc.Images) == 0 && len(sc.Links) == 0 && len(sc.Blocks) == 0 {
				continue
			}
			clean.Sections = append(clean.Sections, sc)
		}
		out.Languages[lang] = clean
	}
	return out
}

func validPageImageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return true
}

func sanitizeLocalizedTagList(tags []Tag) []Tag {
	out := make([]Tag, 0, len(tags))
	byKey := map[string]int{}
	for _, tag := range tags {
		names := map[string]string{}
		for rawLang, rawName := range tag.Names {
			lang := cleanLangKey(rawLang)
			name := truncateBytes(cleanTag(cleanInline(rawName)), maxTagNameBytes)
			if lang != "" && name != "" {
				names[lang] = name
			}
		}
		if len(names) == 0 {
			continue
		}
		key := normalizeTagKey(tag.Key)
		if key == "" {
			key = normalizeTagKey(names[pickTagLang(names, dlTagLocalePreference)])
		}
		if key == "" {
			continue
		}
		if idx, ok := byKey[key]; ok {
			for lang, name := range names {
				if _, exists := out[idx].Names[lang]; !exists {
					out[idx].Names[lang] = name
				}
			}
			continue
		}
		if len(out) >= maxLocalizedTags {
			continue
		}
		byKey[key] = len(out)
		out = append(out, Tag{Key: key, Names: names})
	}
	return out
}

// NormalizeTagKey exposes tag-key normalization to the app package so manual
// tags and localized catalog tags use the same case-insensitive identity.
func NormalizeTagKey(s string) string { return normalizeTagKey(s) }

// LocalizeTagName returns the best name for lang, falling back across the
// preferred locale order.
func LocalizeTagName(tag Tag, lang string) string { return localizedTagName(tag, lang) }

// CleanTag normalizes a single tag name for storage/display.
func CleanTag(s string) string { return cleanTag(cleanInline(s)) }

// ValidHTTPURL reports whether raw is a plain http(s) URL with a host.
func ValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return true
}
