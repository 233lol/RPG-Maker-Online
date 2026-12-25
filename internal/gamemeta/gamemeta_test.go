package gamemeta

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestParseSourceRecognizesBangumiAndDLsite(t *testing.T) {
	cases := []struct {
		raw    string
		source string
		id     string
		target string
	}{
		{"https://bgm.tv/subject/12345", "bangumi", "12345", ""},
		{"http://www.bangumi.tv/subject/42/", "bangumi", "42", ""},
		{"https://api.bgm.tv/v0/subjects/777", "bangumi", "777", ""},
		{"https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html?locale=zh_CN", "dlsite", "RJ123456", "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html?locale=zh_CN"},
		{"https://dlsite.com/maniax/work/=/product_id/rj123456.html", "dlsite", "RJ123456", "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html"},
		{"rj123456", "dlsite", "RJ123456", "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html"},
	}
	for _, tc := range cases {
		source, id, target, err := parseSource(tc.raw)
		if err != nil {
			t.Fatalf("parseSource(%q) error: %v", tc.raw, err)
		}
		if source != tc.source || id != tc.id || target != tc.target {
			t.Fatalf("parseSource(%q) = (%q,%q,%q), want (%q,%q,%q)", tc.raw, source, id, target, tc.source, tc.id, tc.target)
		}
	}
	for _, raw := range []string{"", "ftp://bgm.tv/subject/1", "https://example.com/foo", "javascript:alert(1)"} {
		if _, _, _, err := parseSource(raw); err == nil {
			t.Fatalf("parseSource(%q) expected error", raw)
		}
	}
}

func TestParseBangumi(t *testing.T) {
	body := []byte(`{
		"id": 12345,
		"name": "Original Game",
		"name_cn": "中文游戏",
		"date": "2024-05-06",
		"summary": "第一行\r\n第二行",
		"tags": [
			{"name": "RPG", "count": 10},
			{"name": "剧情", "count": 3},
			{"name": "RPG", "count": 2}
		],
		"infobox": [
			{"key": "开发商", "value": [{"v": "Studio A"}, {"v": "Studio B"}]},
			{"key": "发行商", "value": "Publisher C"},
			{"key": "发行日期", "value": "2024年5月6日"}
		]
	}`)
	meta, err := parseBangumi(body, "12345")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Source != "bangumi" || meta.SourceURL != "https://bgm.tv/subject/12345" {
		t.Fatalf("source = %+v", meta)
	}
	if meta.Title != "中文游戏" || meta.Description != "第一行\n第二行" {
		t.Fatalf("title/desc = %q / %q", meta.Title, meta.Description)
	}
	if meta.Developer != "Studio A / Studio B" || meta.Publisher != "Publisher C" || meta.ReleaseDate != "2024-05-06" {
		t.Fatalf("metadata = %+v", meta)
	}
	if strings.Join(meta.Tags, ",") != "RPG,剧情" {
		t.Fatalf("tags = %v", meta.Tags)
	}
	// Fallback release date from infobox when top-level date is missing.
	body = []byte(`{"id":1,"name":"Game","infobox":[{"key":"发售日","value":"2013年10月5日"}],"tags":[]}`)
	meta, err = parseBangumi(body, "1")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "Game" || meta.ReleaseDate != "2013-10-05" {
		t.Fatalf("fallback metadata = %+v", meta)
	}
	if _, err := parseBangumi([]byte(`not json`), "1"); !errors.Is(err, ErrParseFailed) {
		t.Fatalf("expected parse error, got %v", err)
	}
}

func TestParseDLsite(t *testing.T) {
	body := []byte(`<html><head>
	<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"テスト作品","description":"短い説明","sku":"RJ123456","brand":{"@type":"Brand","name":"テストサークル"}}</script>
	</head><body>
	<dt class="c-productInfo__key">販売日</dt><dd class="c-productInfo__value"><a href="#">2013年10月15日</a></dd>
	<dt class="c-productInfo__key">ジャンル</dt><dd class="c-productInfo__value"><a class="tag">ラブラブ/あまあま</a><a class="tag">処女</a></dd>
	<dt class="c-productInfo__key">作品形式</dt><dd class="c-productInfo__value"><a class="tag">同人ゲーム</a></dd>
	<section class="c-productContent"><div class="c-productContent__text">六花と付き合い始めてから<br />
	デートもキスもした&nbsp;ものの<br /><br />作品です。</div></section>
	</body></html>`)
	target := "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html"
	meta, err := parseDLsite(body, "RJ123456", target)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Source != "dlsite" || meta.SourceURL != target {
		t.Fatalf("source = %+v", meta)
	}
	if meta.Title != "テスト作品" || meta.Developer != "テストサークル" || meta.ReleaseDate != "2013-10-15" {
		t.Fatalf("metadata = %+v", meta)
	}
	if !strings.Contains(meta.Description, "六花と付き合い始めてから\nデートもキスもした") || !strings.Contains(meta.Description, "作品です。") {
		t.Fatalf("description = %q", meta.Description)
	}
	if strings.Join(meta.Tags, ",") != "ラブラブ/あまあま,処女,同人ゲーム" {
		t.Fatalf("tags = %v", meta.Tags)
	}
	if _, err := parseDLsite([]byte(`<html>no product</html>`), "RJ1", target); !errors.Is(err, ErrParseFailed) {
		t.Fatalf("expected parse error, got %v", err)
	}
}

func TestParseDLsiteChineseLabels(t *testing.T) {
	body := []byte(`<html><head>
	<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"中文作品","description":"中文简介","sku":"RJ123456","brand":{"@type":"Brand","name":""}}</script>
	</head><body>
	<dt class="c-productInfo__key">社团名</dt><dd class="c-productInfo__value">测试社团</dd>
	<dt class="c-productInfo__key">发售日</dt><dd class="c-productInfo__value">2013年10月15日</dd>
	<dt class="c-productInfo__key">作品形式</dt><dd class="c-productInfo__value"><a class="tag">漫画</a></dd>
	<dt class="c-productInfo__key">分类</dt><dd class="c-productInfo__value"><a class="tag">亲热/甜蜜</a><a class="tag">处女</a></dd>
	</body></html>`)
	target := "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html?locale=zh_CN"
	meta, err := parseDLsite(body, "RJ123456", target)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "中文作品" || meta.Developer != "测试社团" || meta.ReleaseDate != "2013-10-15" {
		t.Fatalf("metadata = %+v", meta)
	}
	if strings.Join(meta.Tags, ",") != "亲热/甜蜜,处女,漫画" {
		t.Fatalf("tags = %v", meta.Tags)
	}
}

func TestFetcherRestrictsRedirectTargets(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://bgm.tv/subject/1", true},
		{"https://api.bgm.tv/v0/subjects/1", true},
		{"http://www.dlsite.com/maniax/work/=/product_id/RJ123456.html", true},
		{"http://127.0.0.1/secret", false},
		{"http://localhost:8080/", false},
		{"http://169.254.169.254/latest/meta-data/", false},
		{"ftp://bgm.tv/file", false},
		{"https://example.com/", false},
	} {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := validRedirectTarget(u); got != tc.want {
			t.Errorf("validRedirectTarget(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	// A redirect to a private address must be rejected before the second hop.
	f := NewFetcher("")
	calls := 0
	f.Client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"http://127.0.0.1/secret"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    r,
		}, nil
	})
	if _, err := f.Fetch(context.Background(), "https://bgm.tv/subject/1"); err == nil {
		t.Fatal("redirect to loopback succeeded")
	}
	if calls != 1 {
		t.Fatalf("unexpected redirect hop count = %d, want 1", calls)
	}

	// Redirects within the supported metadata hosts still work.
	f2 := NewFetcher("")
	f2.Client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "bgm.tv" {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://api.bgm.tv/v0/subjects/1"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":1,"name":"Redirected"}`)),
			Request:    r,
		}, nil
	})
	meta, err := f2.Fetch(context.Background(), "https://bgm.tv/subject/1")
	if err != nil || meta.Title != "Redirected" {
		t.Fatalf("allowed redirect metadata = %+v, err=%v", meta, err)
	}
}

func TestFetchDLsiteForcesChineseLocale(t *testing.T) {
	var gotURL string
	f := &Fetcher{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body: io.NopCloser(strings.NewReader(
					`<script type="application/ld+json">{"@type":"Product","name":"中文作品","brand":{"name":"社团"}}</script>`,
				)),
				Request: r,
			}, nil
		})},
	}
	for _, raw := range []string{
		"https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html",
		"https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html?locale=ja",
	} {
		if _, err := f.Fetch(context.Background(), raw); err != nil {
			t.Fatalf("fetch %q: %v", raw, err)
		}
		if !strings.Contains(gotURL, "locale=zh_CN") || strings.Contains(gotURL, "locale=ja") {
			t.Fatalf("fetch %q requested %q, want locale=zh_CN", raw, gotURL)
		}
	}
}

func TestFetcherUsesConfiguredClientAndValidatesProxy(t *testing.T) {
	var gotURL, gotUA string
	f := &Fetcher{
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			gotUA = r.Header.Get("User-Agent")
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":9,"name":"Game"}`)),
				Request:    r,
			}, nil
		})},
	}
	meta, err := f.Fetch(context.Background(), "https://bgm.tv/subject/9")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "Game" || gotURL != "https://api.bgm.tv/v0/subjects/9" || gotUA == "" {
		t.Fatalf("meta=%+v url=%q ua=%q", meta, gotURL, gotUA)
	}
	if _, err := (&Fetcher{initErr: ErrInvalidProxy}).Fetch(context.Background(), "https://bgm.tv/subject/9"); !errors.Is(err, ErrInvalidProxy) {
		t.Fatalf("proxy error = %v", err)
	}
	if _, err := NewFetcher("ftp://127.0.0.1:1").Fetch(context.Background(), "https://bgm.tv/subject/9"); !errors.Is(err, ErrInvalidProxy) {
		t.Fatalf("invalid proxy should fail, got %v", err)
	}
	if _, err := f.Fetch(context.Background(), "https://example.com/1"); !errors.Is(err, ErrUnsupportedSource) {
		t.Fatalf("unsupported source error = %v", err)
	}
}

func TestTruncationAndTagLimits(t *testing.T) {
	long := strings.Repeat("中", 1000)
	if got := truncateBytes(long, 120); len(got) > 120 {
		t.Fatalf("truncateBytes length = %d", len(got))
	}
	tags := sanitizeTags([]string{long, "short", "short", "a,b"})
	if len(tags) > 20 || len(strings.Join(tags, " ")) > maxTagsBytes {
		t.Fatalf("tags too large: %d %d", len(tags), len(strings.Join(tags, " ")))
	}
	if tags[0] != "short" && tags[0] != "a/b" {
		t.Fatalf("unexpected tags: %v", tags)
	}
}
