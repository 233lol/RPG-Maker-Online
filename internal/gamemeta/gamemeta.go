// Package gamemeta fetches game metadata from public catalog pages such as
// bgm.tv (Bangumi) and DLsite. It is intentionally self-contained so the
// server can test parsing without depending on the rest of the app package.
package gamemeta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxResponseBytes    = 4 << 20
	maxTitleBytes       = 120
	maxDescriptionBytes = 2000
	maxPersonBytes      = 200
	maxTagsBytes        = 200
	maxDateBytes        = 40
	maxSourceURLBytes   = 500

	bangumiUserAgent = "RPG-Maker-Online/1.0 (game metadata fetcher)"
	dlsiteUserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
)

var (
	ErrInvalidURL        = errors.New("invalid metadata URL")
	ErrUnsupportedSource = errors.New("unsupported metadata source")
	ErrInvalidProxy      = errors.New("invalid metadata proxy URL")
	ErrParseFailed       = errors.New("failed to parse metadata")
)

// Result is the normalized metadata returned by a supported source.
type Result struct {
	Source      string   `json:"source"`
	SourceURL   string   `json:"source_url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Developer   string   `json:"developer"`
	Publisher   string   `json:"publisher"`
	ReleaseDate string   `json:"release_date"`
}

// Fetcher performs outbound metadata requests with an optional proxy.
type Fetcher struct {
	Client         *http.Client
	BangumiAPIBase string
	initErr        error
}

// NewFetcher builds a Fetcher using proxyRaw when non-empty. An empty proxy
// follows net/http's standard environment proxy behavior.
func NewFetcher(proxyRaw string) *Fetcher {
	tr, err := newTransport(proxyRaw)
	if err != nil {
		return &Fetcher{initErr: err}
	}
	return &Fetcher{
		Client: &http.Client{
			Timeout:   25 * time.Second,
			Transport: tr,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				if !validRedirectTarget(req.URL) {
					return fmt.Errorf("%w: redirect to unsupported host %q", ErrUnsupportedSource, req.URL.Host)
				}
				return nil
			},
		},
		BangumiAPIBase: "https://api.bgm.tv",
	}
}

func validRedirectTarget(u *url.URL) bool {
	if u == nil {
		return false
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	return isBangumiHost(host) || isDLsiteHost(host)
}

func newTransport(proxyRaw string) (*http.Transport, error) {
	tr, ok := http.DefaultTransport.(*http.Transport)
	if ok {
		tr = tr.Clone()
	} else {
		tr = &http.Transport{}
	}
	proxyRaw = strings.TrimSpace(proxyRaw)
	if proxyRaw == "" {
		tr.Proxy = http.ProxyFromEnvironment
		return tr, nil
	}
	u, err := url.Parse(proxyRaw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: %q", ErrInvalidProxy, proxyRaw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidProxy, u.Scheme)
	}
	tr.Proxy = http.ProxyURL(u)
	return tr, nil
}

// Fetch detects the provider from rawURL, downloads the catalog entry and
// returns normalized metadata.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Result, error) {
	if f == nil {
		return Result{}, errors.New("nil metadata fetcher")
	}
	if f.initErr != nil {
		return Result{}, f.initErr
	}
	source, id, target, err := parseSource(rawURL)
	if err != nil {
		return Result{}, err
	}
	client := f.Client
	if client == nil {
		fallback := NewFetcher("")
		if fallback.initErr != nil {
			return Result{}, fallback.initErr
		}
		client = fallback.Client
	}
	switch source {
	case "bangumi":
		return f.fetchBangumi(ctx, client, id)
	case "dlsite":
		return f.fetchDLsite(ctx, client, id, target)
	default:
		return Result{}, ErrUnsupportedSource
	}
}

var (
	bangumiHostSuffixes = []string{"bgm.tv", "bangumi.tv", "chii.in"}
	bangumiIDRe         = regexp.MustCompile(`(?i)/(?:subject|subjects)/(\d+)`)
	dlsiteIDRe          = regexp.MustCompile(`(?i)product_id(?:/|=)([a-z]{2}\d{4,})`)
	dlsiteBareIDRe      = regexp.MustCompile(`(?i)^([a-z]{2}\d{4,})$`)
	dlsiteCanonicalIDRe = regexp.MustCompile(`(?i)(product_id/)([a-z]{2}\d{4,})`)
)

func parseSource(rawURL string) (source, id, target string, err error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return "", "", "", ErrInvalidURL
	}
	if m := dlsiteBareIDRe.FindStringSubmatch(raw); m != nil {
		id = strings.ToUpper(m[1])
		return "dlsite", id, "https://www.dlsite.com/maniax/work/=/product_id/" + id + ".html", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", "", ErrInvalidURL
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if isBangumiHost(host) {
		m := bangumiIDRe.FindStringSubmatch(u.Path)
		if m == nil {
			return "", "", "", ErrInvalidURL
		}
		return "bangumi", m[1], "", nil
	}
	if isDLsiteHost(host) {
		m := dlsiteIDRe.FindStringSubmatch(u.Path + "?" + u.RawQuery)
		if m == nil {
			return "", "", "", ErrInvalidURL
		}
		id = strings.ToUpper(m[1])
		canonical := *u
		canonical.Scheme = "https"
		canonical.Host = "www.dlsite.com"
		canonical.Fragment = ""
		canonical.Path = dlsiteCanonicalIDRe.ReplaceAllStringFunc(canonical.Path, func(s string) string {
			parts := dlsiteCanonicalIDRe.FindStringSubmatch(s)
			if len(parts) != 3 {
				return s
			}
			return parts[1] + strings.ToUpper(parts[2])
		})
		// The bare product ID is also a valid DLsite page URL; keep a usable
		// canonical form even if the product_id appeared only in the query.
		if !dlsiteIDRe.MatchString(canonical.Path) {
			canonical.Path = "/maniax/work/=/product_id/" + id + ".html"
			canonical.RawQuery = ""
		}
		return "dlsite", id, truncateBytes(canonical.String(), maxSourceURLBytes), nil
	}
	return "", "", "", ErrUnsupportedSource
}

func isBangumiHost(host string) bool {
	for _, suffix := range bangumiHostSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func isDLsiteHost(host string) bool {
	return host == "dlsite.com" || strings.HasSuffix(host, ".dlsite.com") ||
		host == "dlsite.jp" || strings.HasSuffix(host, ".dlsite.jp")
}

func (f *Fetcher) fetchBangumi(ctx context.Context, client *http.Client, id string) (Result, error) {
	base := strings.TrimRight(strings.TrimSpace(f.BangumiAPIBase), "/")
	if base == "" {
		base = "https://api.bgm.tv"
	}
	endpoint := base + "/v0/subjects/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", bangumiUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body)
	if err != nil {
		return Result{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("bangumi returned HTTP %d", resp.StatusCode)
	}
	return parseBangumi(body, id)
}

type bgmInfobox struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

type bgmSubject struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	NameCN  string `json:"name_cn"`
	Date    string `json:"date"`
	Summary string `json:"summary"`
	Tags    []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	} `json:"tags"`
	Infobox []bgmInfobox `json:"infobox"`
}

func parseBangumi(body []byte, id string) (Result, error) {
	var sub bgmSubject
	if err := json.Unmarshal(body, &sub); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrParseFailed, err)
	}
	if sub.ID == 0 && id != "" {
		if _, err := fmt.Sscanf(id, "%d", &sub.ID); err != nil {
			sub.ID = 0
		}
	}
	title := cleanInline(sub.NameCN)
	if title == "" {
		title = cleanInline(sub.Name)
	}
	if title == "" {
		return Result{}, ErrParseFailed
	}
	bestTags := append([]struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}{}, sub.Tags...)
	sort.SliceStable(bestTags, func(i, j int) bool { return bestTags[i].Count > bestTags[j].Count })
	tagNames := make([]string, 0, len(bestTags))
	for _, t := range bestTags {
		tagNames = append(tagNames, t.Name)
	}

	release := normalizeDate(sub.Date)
	if release == "" {
		release = normalizeDate(infoboxValue(sub.Infobox, "发行日期", "发售日期", "发售日", "发行日", "发行时间", "上市日期", "发售时间", "Release date", "発売日", "配信日"))
	}
	developer := infoboxJoined(sub.Infobox, "开发商", "开发", "制作", "制作公司", "制作厂商", "厂商", "开发团队", "游戏开发商", "開発", "会社", "Developer", "Studio")
	publisher := infoboxJoined(sub.Infobox, "发行商", "发行", "发行公司", "出版", "Publisher", "販売", "発売")
	canonicalID := sub.ID
	if canonicalID <= 0 {
		if _, err := fmt.Sscanf(id, "%d", &canonicalID); err != nil {
			canonicalID = 0
		}
	}
	sourceURL := ""
	if canonicalID > 0 {
		sourceURL = fmt.Sprintf("https://bgm.tv/subject/%d", canonicalID)
	}
	return Result{
		Source:      "bangumi",
		SourceURL:   truncateBytes(sourceURL, maxSourceURLBytes),
		Title:       truncateBytes(title, maxTitleBytes),
		Description: truncateBytes(normalizeText(sub.Summary), maxDescriptionBytes),
		Tags:        sanitizeTags(tagNames),
		Developer:   truncateBytes(developer, maxPersonBytes),
		Publisher:   truncateBytes(publisher, maxPersonBytes),
		ReleaseDate: truncateBytes(release, maxDateBytes),
	}, nil
}

func infoboxValue(infobox []bgmInfobox, keys ...string) string {
	values := infoboxValues(infobox, keys...)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func infoboxJoined(infobox []bgmInfobox, keys ...string) string {
	values := infoboxValues(infobox, keys...)
	return strings.Join(values, " / ")
}

func infoboxValues(infobox []bgmInfobox, keys ...string) []string {
	wanted := make(map[string]bool, len(keys))
	for _, k := range keys {
		wanted[strings.ToLower(strings.TrimSpace(k))] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, key := range keys {
		for _, item := range infobox {
			if !strings.EqualFold(strings.TrimSpace(item.Key), strings.TrimSpace(key)) {
				continue
			}
			for _, raw := range decodeInfoboxValues(item.Value) {
				v := cleanInline(raw)
				if v == "" || seen[v] {
					continue
				}
				seen[v] = true
				out = append(out, v)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func decodeInfoboxValues(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var num json.Number
	if json.Unmarshal(raw, &num) == nil {
		return []string{num.String()}
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			out = append(out, decodeInfoboxValues(item)...)
		}
		return out
	}
	var obj struct {
		V string `json:"v"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.V != "" {
		return []string{obj.V}
	}
	return nil
}

func (f *Fetcher) fetchDLsite(ctx context.Context, client *http.Client, id, target string) (Result, error) {
	// DLsite chooses the page language from the locale query parameter rather
	// than Accept-Language; force Simplified Chinese so metadata and tags come
	// back localized even when the pasted URL has no locale or a different one.
	reqURL := target
	if u, err := url.Parse(target); err == nil {
		q := u.Query()
		q.Set("locale", "zh_CN")
		u.RawQuery = q.Encode()
		reqURL = u.String()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", dlsiteUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,ja;q=0.8,en;q=0.7")
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body)
	if err != nil {
		return Result{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("dlsite returned HTTP %d", resp.StatusCode)
	}
	return parseDLsite(body, id, target)
}

var (
	ldJSONRe           = regexp.MustCompile(`(?is)<script[^>]*type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	dlsiteContentRe    = regexp.MustCompile(`(?is)<div[^>]*class=["'][^"']*c-productContent__text[^"']*["'][^>]*>(.*?)</div>`)
	dlsiteAnchorRe     = regexp.MustCompile(`(?is)<a[^>]*>(.*?)</a>`)
	htmlTagRe          = regexp.MustCompile(`(?s)<[^>]*>`)
	htmlBrRe           = regexp.MustCompile(`(?i)<br\s*/?>[ \t\r\n]*`)
	multipleNewlinesRe = regexp.MustCompile(`\n{3,}`)
	yearMonthDayJpRe   = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2})日$`)
	yearMonthJpRe      = regexp.MustCompile(`^(\d{4})年(\d{1,2})月$`)
	separatedDateRe    = regexp.MustCompile(`^(\d{4})[/.](\d{1,2})[/.](\d{1,2})$`)
)

type dlsiteProductLD struct {
	Type        json.RawMessage `json:"@type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Sku         string          `json:"sku"`
	Brand       struct {
		Name string `json:"name"`
	} `json:"brand"`
	Offers struct {
		URL string `json:"url"`
	} `json:"offers"`
}

func parseDLsite(body []byte, id, target string) (Result, error) {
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
		return Result{}, ErrParseFailed
	}
	description := ""
	if m := dlsiteContentRe.FindSubmatch(body); len(m) >= 2 {
		description = cleanHTMLFragment(string(m[1]))
	}
	if description == "" {
		description = normalizeText(product.Description)
	}
	brand := cleanInline(product.Brand.Name)
	if brand == "" {
		brand = dlsiteInfoText(body, "サークル名", "ブランド", "サークル", "社团名", "社團名")
	}
	release := normalizeDate(dlsiteInfoText(body, "販売日", "配信開始日", "発売日", "販売開始日", "发售日", "發售日"))
	var tagNames []string
	for _, key := range []string{"ジャンル", "分类", "分類", "作品形式"} {
		tagNames = append(tagNames, dlsiteInfoLinks(body, key)...)
	}
	if len(tagNames) == 0 {
		if genres := strings.TrimSpace(dlsiteInfoText(body, "ジャンル", "分类", "分類")); genres != "" {
			tagNames = strings.Fields(genres)
		}
	}
	return Result{
		Source:      "dlsite",
		SourceURL:   truncateBytes(target, maxSourceURLBytes),
		Title:       truncateBytes(title, maxTitleBytes),
		Description: truncateBytes(description, maxDescriptionBytes),
		Tags:        sanitizeTags(tagNames),
		Developer:   truncateBytes(brand, maxPersonBytes),
		Publisher:   "",
		ReleaseDate: truncateBytes(release, maxDateBytes),
	}, nil
}

func dlsiteInfoRaw(body []byte, keys ...string) string {
	for _, key := range keys {
		re := regexp.MustCompile(`(?is)<dt[^>]*>\s*` + regexp.QuoteMeta(key) + `\s*</dt>\s*<dd[^>]*>(.*?)</dd>`)
		if m := re.FindSubmatch(body); len(m) >= 2 {
			return string(m[1])
		}
	}
	return ""
}

func dlsiteInfoText(body []byte, keys ...string) string {
	raw := dlsiteInfoRaw(body, keys...)
	if raw == "" {
		return ""
	}
	return cleanHTMLInline(raw)
}

func dlsiteInfoLinks(body []byte, keys ...string) []string {
	raw := dlsiteInfoRaw(body, keys...)
	if raw == "" {
		return nil
	}
	var out []string
	for _, m := range dlsiteAnchorRe.FindAllStringSubmatch(raw, -1) {
		if len(m) >= 2 {
			if text := cleanHTMLInline(m[1]); text != "" {
				out = append(out, text)
			}
		}
	}
	if len(out) == 0 {
		if text := cleanHTMLInline(raw); text != "" {
			out = append(out, strings.Fields(text)...)
		}
	}
	return out
}

func cleanHTMLInline(s string) string {
	s = html.UnescapeString(htmlTagRe.ReplaceAllString(s, " "))
	return cleanInline(s)
}

func cleanHTMLFragment(s string) string {
	s = htmlBrRe.ReplaceAllString(s, "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return normalizeText(strings.Join(lines, "\n"))
}

func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, errors.New("response too large")
	}
	return data, nil
}

func cleanInline(s string) string {
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSpace(s)
	s = multipleNewlinesRe.ReplaceAllString(s, "\n\n")
	return s
}

func normalizeDate(s string) string {
	s = cleanInline(s)
	if s == "" {
		return ""
	}
	if m := yearMonthDayJpRe.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("%s-%s-%s", m[1], pad2(m[2]), pad2(m[3]))
	}
	if m := yearMonthJpRe.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("%s-%s", m[1], pad2(m[2]))
	}
	if m := separatedDateRe.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("%s-%s-%s", m[1], pad2(m[2]), pad2(m[3]))
	}
	return s
}

func pad2(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

func sanitizeTags(names []string) []string {
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	used := 0
	for _, raw := range names {
		tag := cleanTag(raw)
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		cost := len(tag)
		if len(out) > 0 {
			cost++
		}
		if len(out) >= 20 || used+cost > maxTagsBytes {
			continue
		}
		seen[key] = true
		out = append(out, tag)
		used += cost
	}
	return out
}

func cleanTag(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.NewReplacer(",", "/", "，", "/").Replace(s)
	return strings.TrimSpace(s)
}

func truncateBytes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	ellipsis := "…"
	if max <= len(ellipsis) {
		ellipsis = ""
	}
	limit := max - len(ellipsis)
	cut := s
	for len(cut) > limit {
		_, size := utf8.DecodeLastRuneInString(cut)
		if size <= 0 {
			break
		}
		cut = cut[:len(cut)-size]
	}
	return cut + ellipsis
}
