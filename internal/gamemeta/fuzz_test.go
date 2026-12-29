package gamemeta

import (
	"testing"
)

func FuzzParseBangumi(f *testing.F) {
	f.Add([]byte(`{"id":12345,"name":"Test","name_cn":"测试","summary":"Intro","date":"2023-04-05","tags":[{"name":"RPG","count":3},{"name":"RPG","count":2}]}`))
	f.Add([]byte(`{"id":1,"name":"Only Name"}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := parseBangumi(body, "12345")
		if err != nil {
			return
		}
		if res.Source != "bangumi" {
			t.Fatalf("source = %q", res.Source)
		}
	})
}

func FuzzParseDLsite(f *testing.F) {
	target := "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html"
	f.Add([]byte(`<html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"作品","description":"desc","sku":"RJ123456","brand":{"@type":"Brand","name":"サークル"}}</script></head><body><dt class="c-productInfo__key">販売日</dt><dd class="c-productInfo__value">2013年10月15日</dd><dt class="c-productInfo__key">ジャンル</dt><dd class="c-productInfo__value"><a class="tag">RPG</a></dd><section class="c-productContent"><div class="c-productContent__text">text<br />line</div></section></body></html>`), target)
	f.Add([]byte(`<html><head><script type="application/ld+json">{"@type":"Product","name":"中文","brand":{"name":""}}</script></head><body><dt class="c-productInfo__key">作品形式</dt><dd class="c-productInfo__value"><a class="tag">漫画</a></dd></body></html>`), "https://www.dlsite.com/maniax/work/=/product_id/RJ1.html?locale=zh_CN")
	f.Add([]byte(`<html></html>`), target)
	f.Add([]byte(`<script type="application/ld+json">{"@type":"Product"}</script>`), target)
	f.Fuzz(func(t *testing.T, body []byte, target string) {
		if len(target) > 512 {
			target = target[:512]
		}
		res, err := parseDLsite(body, "RJ123456", target)
		if err == nil && res.Source != "dlsite" {
			t.Fatalf("source = %q", res.Source)
		}
		_, _ = parseDLsitePage(body, target, LangJaJP)
		_ = parseDLsiteSections(body, target)
	})
}

func FuzzParseGenericCatalog(f *testing.F) {
	canonical := canonicalGetchuURL("123456")
	f.Add([]byte(`<html><head><meta property="og:title" content="Generic Game"><meta property="og:description" content="Desc"><script type="application/ld+json">{"@type":"Product","name":"JP","description":"LD","datePublished":"2023-04-05","brand":{"name":"Brand"},"genre":["RPG"]}</script><title>Fallback</title></head></html>`))
	f.Add([]byte(`<html><head><meta name="description" content="Meta desc"><title>Only Title</title></head></html>`))
	f.Add([]byte(`<html><head><title>Broken &amp; Title</title></head></html>`))
	f.Add([]byte(`<html></html>`))
	f.Fuzz(func(t *testing.T, body []byte) {
		res, err := parseGenericCatalog(body, "getchu", "123456", canonical)
		if err != nil {
			return
		}
		if res.Title == "" {
			t.Fatalf("empty title accepted")
		}
	})
}

func FuzzParseSteamAndVNDB(f *testing.F) {
	f.Add([]byte(`{"123":{"success":true,"data":{"name":"Steam Game","short_description":"Short <b>desc</b>","detailed_description":"<p>Long</p>","developers":["Dev"],"publishers":["Pub"],"release_date":{"date":"12 Mar, 2021"},"genres":[{"description":"RPG"}]}}}`))
	f.Add([]byte(`{"results":[{"id":"v1","title":"Visual Novel","description":"[url=https://vndb.org]Link[/url] [b]Bold[/b] line[br]next &amp; end","released":"2020-04-01","developers":[{"name":"Studio"}],"tags":[{"name":"Drama","rating":2.5}]}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, body []byte) {
		_, _ = parseSteam(body, "123")
		_, _ = parseVNDB(body, "123")
	})
}
