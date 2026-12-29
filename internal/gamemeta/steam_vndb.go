package gamemeta

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	steamAppIDRe  = regexp.MustCompile(`(?i)/(?:app|apps)/(\d+)`)
	steamBareIDRe = regexp.MustCompile(`(?i)^(?:steam:)?(\d{3,12})$`)
	vndbVNIDRe    = regexp.MustCompile(`(?i)/v(\d+)`)
	vndbBareIDRe  = regexp.MustCompile(`(?i)^(?:vndb:)?v?(\d{1,9})$`)
	vndbMarkupRe  = regexp.MustCompile(`(?i)\[/?(?:url|img|b|i|u|s|code|quote|spoiler|center|raw)(?:=[^\]]*)?\]`)
)

func isSteamHost(host string) bool {
	for _, suffix := range []string{"steampowered.com", "steamcommunity.com"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func isVNDBHost(host string) bool {
	return host == "vndb.org" || strings.HasSuffix(host, ".vndb.org")
}

func canonicalSteamURL(id string) string {
	return "https://store.steampowered.com/app/" + id + "/"
}

func canonicalVNDBURL(id string) string {
	return "https://vndb.org/v" + id
}

func parseSteamSource(raw string) (id, target string, ok bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "steam:") || !strings.ContainsAny(raw, "./:") {
		if m := steamBareIDRe.FindStringSubmatch(raw); m != nil {
			return m[1], canonicalSteamURL(m[1]), true
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !isSteamHost(host) {
		return "", "", false
	}
	m := steamAppIDRe.FindStringSubmatch(u.Path)
	if m == nil {
		return "", "", false
	}
	return m[1], canonicalSteamURL(m[1]), true
}

func parseVNDBSource(raw string) (id, target string, ok bool) {
	raw = strings.TrimSpace(raw)
	if m := vndbBareIDRe.FindStringSubmatch(raw); m != nil && !strings.Contains(raw, ".") {
		// Bare "v123" or "vndb:v123" only; plain digits are treated as VNDB vn IDs as well.
		if strings.HasPrefix(strings.ToLower(raw), "v") || strings.HasPrefix(strings.ToLower(raw), "vndb:") {
			return m[1], canonicalVNDBURL(m[1]), true
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !isVNDBHost(host) {
		return "", "", false
	}
	m := vndbVNIDRe.FindStringSubmatch(u.Path)
	if m == nil {
		return "", "", false
	}
	return m[1], canonicalVNDBURL(m[1]), true
}

type steamAppDetailsResponse struct {
	Success bool `json:"success"`
	Data    struct {
		Name                string   `json:"name"`
		ShortDescription    string   `json:"short_description"`
		DetailedDescription string   `json:"detailed_description"`
		AboutTheGame        string   `json:"about_the_game"`
		Developers          []string `json:"developers"`
		Publishers          []string `json:"publishers"`
		ReleaseDate         struct {
			Date string `json:"date"`
		} `json:"release_date"`
		Genres []struct {
			Description string `json:"description"`
		} `json:"genres"`
	} `json:"data"`
}

func parseSteam(body []byte, id string) (Result, error) {
	var payload map[string]steamAppDetailsResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrParseFailed, err)
	}
	entry, ok := payload[id]
	if !ok {
		for _, v := range payload {
			entry = v
			ok = true
			break
		}
	}
	if !ok || !entry.Success {
		return Result{}, ErrParseFailed
	}
	title := cleanInline(entry.Data.Name)
	if title == "" {
		return Result{}, ErrParseFailed
	}
	desc := strings.TrimSpace(entry.Data.ShortDescription)
	if desc == "" {
		desc = strings.TrimSpace(entry.Data.DetailedDescription)
		if desc == "" {
			desc = strings.TrimSpace(entry.Data.AboutTheGame)
		}
	}
	if desc != "" {
		desc = cleanHTMLFragment(desc)
	}
	tags := make([]string, 0, len(entry.Data.Genres))
	for _, g := range entry.Data.Genres {
		tags = append(tags, g.Description)
	}
	release := normalizeDate(entry.Data.ReleaseDate.Date)
	if strings.EqualFold(release, "coming soon") || strings.EqualFold(release, "to be announced") {
		release = ""
	}
	return Result{
		Source:      "steam",
		SourceURL:   canonicalSteamURL(id),
		Title:       truncateBytes(title, maxTitleBytes),
		Description: truncateBytes(normalizeText(desc), maxDescriptionBytes),
		Tags:        sanitizeTags(tags),
		Developer:   truncateBytes(strings.Join(entry.Data.Developers, " / "), maxPersonBytes),
		Publisher:   truncateBytes(strings.Join(entry.Data.Publishers, " / "), maxPersonBytes),
		ReleaseDate: truncateBytes(release, maxDateBytes),
	}, nil
}

type vndbVNResponse struct {
	Results []struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Released    string `json:"released"`
		Developers  []struct {
			Name string `json:"name"`
		} `json:"developers"`
		Tags []struct {
			Name   string  `json:"name"`
			Rating float64 `json:"rating"`
		} `json:"tags"`
	} `json:"results"`
}

func parseVNDB(body []byte, id string) (Result, error) {
	var payload vndbVNResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrParseFailed, err)
	}
	if len(payload.Results) == 0 {
		return Result{}, ErrParseFailed
	}
	vn := payload.Results[0]
	title := cleanInline(vn.Title)
	if title == "" {
		return Result{}, ErrParseFailed
	}
	desc := strings.TrimSpace(vn.Description)
	if desc != "" {
		desc = vndbMarkupRe.ReplaceAllString(desc, "")
		desc = html.UnescapeString(desc)
		desc = strings.ReplaceAll(desc, "[br]", "\n")
		desc = normalizeText(desc)
	}
	sortedTags := append([]struct {
		Name   string  `json:"name"`
		Rating float64 `json:"rating"`
	}{}, vn.Tags...)
	sort.SliceStable(sortedTags, func(i, j int) bool { return sortedTags[i].Rating > sortedTags[j].Rating })
	tagNames := make([]string, 0, len(sortedTags))
	for _, t := range sortedTags {
		tagNames = append(tagNames, t.Name)
	}
	devs := make([]string, 0, len(vn.Developers))
	for _, d := range vn.Developers {
		if name := cleanInline(d.Name); name != "" {
			devs = append(devs, name)
		}
	}
	canonicalID := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(vn.ID)), "v")
	if canonicalID == "" {
		canonicalID = id
	}
	return Result{
		Source:      "vndb",
		SourceURL:   canonicalVNDBURL(canonicalID),
		Title:       truncateBytes(title, maxTitleBytes),
		Description: truncateBytes(desc, maxDescriptionBytes),
		Tags:        sanitizeTags(tagNames),
		Developer:   truncateBytes(strings.Join(devs, " / "), maxPersonBytes),
		Publisher:   "",
		ReleaseDate: truncateBytes(normalizeDate(vn.Released), maxDateBytes),
	}, nil
}

var steamLocales = []struct {
	Query string
	Lang  string
}{
	{"english", LangEnUS},
	{"schinese", LangZhCN},
	{"tchinese", LangZhTW},
	{"japanese", LangJaJP},
	{"koreana", LangKoKR},
}

func (f *Fetcher) fetchSteamLocale(ctx context.Context, client *http.Client, id, locale string) ([]byte, error) {
	base := strings.TrimRight(strings.TrimSpace(f.SteamAPIBase), "/")
	if base == "" {
		base = "https://store.steampowered.com"
	}
	endpoint := base + "/api/appdetails?appids=" + url.QueryEscape(id) + "&l=" + url.QueryEscape(locale) + "&cc=us"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", dlsiteUserAgent)
	req.Header.Set("Accept", "application/json")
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
		return nil, fmt.Errorf("steam returned HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func (f *Fetcher) fetchSteam(ctx context.Context, client *http.Client, id string) (Result, error) {
	body, err := f.fetchSteamLocale(ctx, client, id, "english")
	if err != nil {
		return Result{}, err
	}
	result, err := parseSteam(body, id)
	if err != nil {
		return Result{}, err
	}
	// Collect localized descriptions for the source page viewer so users can
	// read Steam metadata in their own language.
	languages := map[string]LanguageContent{}
	for _, loc := range steamLocales {
		raw := body
		if loc.Query != "english" {
			if b, lerr := f.fetchSteamLocale(ctx, client, id, loc.Query); lerr == nil {
				raw = b
			} else {
				continue
			}
		}
		parsed, perr := parseSteam(raw, id)
		if perr != nil || parsed.Title == "" {
			continue
		}
		tags := append([]string(nil), parsed.Tags...)
		languages[loc.Lang] = LanguageContent{
			Title: parsed.Title, Description: parsed.Description,
			Developer: parsed.Developer, Publisher: parsed.Publisher,
			ReleaseDate: parsed.ReleaseDate, Tags: tags,
		}
	}
	if len(languages) > 0 {
		result.Page = &Page{
			Source: "steam", SourceKey: "steam:" + id, SourceURL: result.SourceURL,
			FetchedAt: time.Now().Unix(), Languages: languages,
		}
	}
	return result, nil
}

func (f *Fetcher) fetchVNDB(ctx context.Context, client *http.Client, id string) (Result, error) {
	base := strings.TrimRight(strings.TrimSpace(f.VNDBAPIBase), "/")
	if base == "" {
		base = "https://api.vndb.org/kana"
	}
	payload, err := json.Marshal(map[string]any{
		"filters": []any{"id", "=", "v" + id},
		"fields":  "id,title,description,released,developers{name},tags{name,rating}",
	})
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/vn", bytes.NewReader(payload))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", bangumiUserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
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
		return Result{}, fmt.Errorf("vndb returned HTTP %d", resp.StatusCode)
	}
	return parseVNDB(body, id)
}
