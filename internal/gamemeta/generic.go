package gamemeta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	getchuIDRe      = regexp.MustCompile(`(?i)[?&]id=(\d+)`)
	getchuBareRe    = regexp.MustCompile(`(?i)^(?:getchu:)?(\d{3,8})$`)
	fanzaCIDRe      = regexp.MustCompile(`(?i)/cid(?:=|/)([a-z0-9_]+)`)
	fanzaBareRe     = regexp.MustCompile(`(?i)^(?:fanza:|dmm:)?(d_\d+|\d{4,})$`)
	htmlTitleRe     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	ogDescriptionRe = regexp.MustCompile(`(?is)<meta[^>]+(?:name|property)=["'](?:og:description|description)["'][^>]+content=["']([^"']*)["']`)
)

func isGetchuHost(host string) bool {
	return host == "getchu.com" || strings.HasSuffix(host, ".getchu.com")
}

func isFANZAHost(host string) bool {
	for _, suffix := range []string{"dmm.co.jp", "dmm.com", "fanza.co.jp", "fanza.com"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func canonicalGetchuURL(id string) string {
	return "https://www.getchu.com/soft.phtml?id=" + id
}

func canonicalFANZAURL(cid string) string {
	return "https://www.dmm.co.jp/dc/doujin/-/detail/=/cid=" + cid + "/"
}

func parseGetchuSource(raw string) (id, target string, ok bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "getchu:") || (!strings.ContainsAny(raw, "./:") && getchuBareRe.MatchString(raw)) {
		if m := getchuBareRe.FindStringSubmatch(raw); m != nil {
			return m[1], canonicalGetchuURL(m[1]), true
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !isGetchuHost(host) {
		return "", "", false
	}
	m := getchuIDRe.FindStringSubmatch(u.Path + "?" + u.RawQuery)
	if m == nil {
		return "", "", false
	}
	return m[1], canonicalGetchuURL(m[1]), true
}

func parseFANZASource(raw string) (id, target string, ok bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "fanza:") || strings.HasPrefix(strings.ToLower(raw), "dmm:") || (!strings.ContainsAny(raw, "./:") && fanzaBareRe.MatchString(raw)) {
		if m := fanzaBareRe.FindStringSubmatch(raw); m != nil {
			id = strings.ToLower(m[1])
			return id, canonicalFANZAURL(id), true
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !isFANZAHost(host) {
		return "", "", false
	}
	m := fanzaCIDRe.FindStringSubmatch(u.Path + "?" + u.RawQuery)
	if m == nil {
		return "", "", false
	}
	id = strings.ToLower(m[1])
	return id, canonicalFANZAURL(id), true
}

type genericLDProduct struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Image       json.RawMessage `json:"image"`
	Brand       json.RawMessage `json:"brand"`
	Author      json.RawMessage `json:"author"`
	Date        string          `json:"datePublished"`
	Released    string          `json:"releaseDate"`
	Genre       json.RawMessage `json:"genre"`
	Keywords    json.RawMessage `json:"keywords"`
	URL         string          `json:"url"`
}

func jsonStrings(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = cleanInline(s)
		if s == "" {
			return nil
		}
		return []string{s}
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		out := []string{}
		for _, item := range arr {
			out = append(out, jsonStrings(item)...)
		}
		return out
	}
	var obj struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if v := cleanInline(obj.Name); v != "" {
			return []string{v}
		}
		if v := cleanInline(obj.Text); v != "" {
			return []string{v}
		}
	}
	return nil
}

func htmlMetaContent(body []byte, names ...string) string {
	for _, name := range names {
		re := regexp.MustCompile(`(?is)<meta[^>]+(?:name|property)=["']` + regexp.QuoteMeta(name) + `["'][^>]+content=["']([^"']*)["']`)
		if m := re.FindSubmatch(body); m != nil {
			if v := cleanInline(string(m[1])); v != "" {
				return v
			}
		}
		re = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]+(?:name|property)=["']` + regexp.QuoteMeta(name) + `["']`)
		if m := re.FindSubmatch(body); m != nil {
			if v := cleanInline(string(m[1])); v != "" {
				return v
			}
		}
	}
	return ""
}

func parseGenericCatalog(body []byte, source, id, canonicalURL string) (Result, error) {
	var title, desc, developer, publisher, release string
	var tags []string

	var ld genericLDProduct
	if m := ldJSONRe.FindSubmatch(body); m != nil {
		_ = json.Unmarshal(m[1], &ld)
		title = cleanInline(ld.Name)
		desc = normalizeText(cleanHTMLFragment(ld.Description))
		if devs := jsonStrings(ld.Brand); len(devs) > 0 {
			developer = devs[0]
		}
		if len(developer) == 0 {
			if devs := jsonStrings(ld.Author); len(devs) > 0 {
				developer = devs[0]
			}
		}
		tags = append(tags, jsonStrings(ld.Genre)...)
		tags = append(tags, jsonStrings(ld.Keywords)...)
		release = normalizeDate(ld.Date)
		if release == "" {
			release = normalizeDate(ld.Released)
		}
	}
	if title == "" {
		title = htmlMetaContent(body, "og:title", "twitter:title")
	}
	if title == "" {
		if m := htmlTitleRe.FindSubmatch(body); m != nil {
			title = cleanInline(cleanHTMLFragment(string(m[1])))
		}
	}
	if desc == "" {
		desc = htmlMetaContent(body, "og:description", "description", "twitter:description")
		if desc == "" {
			if m := ogDescriptionRe.FindSubmatch(body); m != nil {
				desc = cleanInline(string(m[1]))
			}
		}
	}
	if developer == "" {
		developer = htmlMetaContent(body, "product:brand", "brand")
	}
	if publisher == "" {
		publisher = htmlMetaContent(body, "product:manufacturer")
	}
	if release == "" {
		release = normalizeDate(htmlMetaContent(body, "product:release_date", "release_date", "datePublished"))
	}
	if len(tags) == 0 {
		if kw := htmlMetaContent(body, "keywords"); kw != "" {
			for _, part := range strings.FieldsFunc(kw, func(r rune) bool { return r == ',' || r == '、' || r == '，' }) {
				tags = append(tags, part)
			}
		}
	}
	if title == "" {
		return Result{}, ErrParseFailed
	}
	_ = id
	return Result{
		Source:      source,
		SourceURL:   canonicalURL,
		Title:       truncateBytes(title, maxTitleBytes),
		Description: truncateBytes(normalizeText(desc), maxDescriptionBytes),
		Tags:        sanitizeTags(tags),
		Developer:   truncateBytes(developer, maxPersonBytes),
		Publisher:   truncateBytes(publisher, maxPersonBytes),
		ReleaseDate: truncateBytes(release, maxDateBytes),
	}, nil
}

func (f *Fetcher) fetchGenericCatalog(ctx context.Context, client *http.Client, source, id, urlStr string) (Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", dlsiteUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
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
		return Result{}, fmt.Errorf("%s returned HTTP %d", source, resp.StatusCode)
	}
	return parseGenericCatalog(body, source, id, urlStr)
}
