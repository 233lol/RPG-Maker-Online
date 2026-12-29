package gamequery

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestParseDefaultsAndFallbacks(t *testing.T) {
	p := Parse(url.Values{
		"access":    {"bogus"},
		"engine":    {"xx"},
		"storage":   {"yy"},
		"status":    {"zz"},
		"health":    {"nope"},
		"sort":      {"nope"},
		"order":     {"sideways"},
		"page":      {"-3"},
		"page_size": {"1000"},
	})
	if p.Access != "all" || p.Engine != "all" || p.Storage != "all" || p.Status != "all" || p.Health != "all" {
		t.Fatalf("filters not normalized: %+v", p)
	}
	if p.Sort != "name" || p.Order != "asc" || p.Page != 1 || p.PageSize != 100 {
		t.Fatalf("paging/sort not normalized: %+v", p)
	}
	if p.HasFilter() {
		t.Fatalf("default params should have no filter: %+v", p)
	}
}

func TestParseTrimsAndLowercases(t *testing.T) {
	p := Parse(url.Values{
		"q":         {"  Zeta "},
		"access":    {" Restricted "},
		"engine":    {" MZ "},
		"storage":   {" Archive "},
		"status":    {" Enabled "},
		"health":    {" Error "},
		"tag":       {" Action "},
		"sort":      {" Updated "},
		"order":     {" DESC "},
		"page":      {"2"},
		"page_size": {"50"},
	})
	want := Params{
		Q: "Zeta", Access: "restricted", Engine: "mz", Storage: "archive",
		Status: "enabled", Health: "error", Tag: "Action", Sort: "updated",
		Order: "desc", Page: 2, PageSize: 50,
	}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("Parse = %+v, want %+v", p, want)
	}
	if !p.HasFilter() {
		t.Fatal("expected filter to be detected")
	}
	// Non-name sorts default to descending when order is omitted.
	desc := Parse(url.Values{"sort": {"rating"}})
	if desc.Order != "desc" {
		t.Fatalf("rating default order = %q, want desc", desc.Order)
	}
	// Default page size.
	if got := Parse(url.Values{}).PageSize; got != 20 {
		t.Fatalf("default page size = %d, want 20", got)
	}
}

func TestWhereFiltersAndArgs(t *testing.T) {
	p := Parse(url.Values{
		"q":       {"a_b%c"},
		"engine":  {"mv"},
		"storage": {"archive"},
		"status":  {"disabled"},
		"tag":     {"Action;Now"},
		"health":  {"ok"},
	})
	where, args := Where(p, true)
	for _, frag := range []string{
		"g.deleted_at=0",
		"LOWER(TRIM(COALESCE(g.engine,'')))=?",
		"(g.storage_kind",
		"g.enabled=0",
		`LIKE ? ESCAPE '\'`,
		"EXISTS (SELECT 1 FROM game_health gh WHERE gh.game_id=g.id AND gh.status='ok')",
	} {
		if !strings.Contains(where, frag) {
			t.Errorf("where missing %q:\n%s", frag, where)
		}
	}
	// access=all adds no access clause even when includeAccess is true.
	if strings.Contains(where, "access_mode") {
		t.Errorf("unexpected access clause: %s", where)
	}
	// engine + storage archive(no arg) + tag + 7 search columns
	if len(args) != 1+1+7 {
		t.Fatalf("args len = %d (%v), want 9", len(args), args)
	}
	if args[0] != "mv" {
		t.Errorf("engine arg = %v", args[0])
	}
	if args[1] != "%|action;now|%" {
		t.Errorf("tag arg = %v", args[1])
	}
	// LIKE wildcards in the search term must be escaped.
	wantPattern := `%a\_b\%c%`
	for _, a := range args[2:] {
		if a != wantPattern {
			t.Errorf("search arg = %v, want %v", a, wantPattern)
		}
	}

	// Storage buckets other than archive compare by equality.
	_, s3args := Where(Parse(url.Values{"storage": {"s3"}}), false)
	if len(s3args) != 1 || s3args[0] != "s3" {
		t.Fatalf("s3 args = %v", s3args)
	}
	if p := Parse(url.Values{"storage": {" Remote "}}); p.Storage != "remote" {
		t.Fatalf("remote storage filter = %q", p.Storage)
	}
	remoteWhere, remoteArgs := Where(Parse(url.Values{"storage": {"remote"}}), false)
	if !strings.Contains(remoteWhere, "('remote','node','agent')") || len(remoteArgs) != 1 || remoteArgs[0] != "remote" {
		t.Fatalf("remote where=%q args=%v", remoteWhere, remoteArgs)
	}

	accessOnly := Parse(url.Values{"access": {"restricted"}})
	if w, _ := Where(accessOnly, false); strings.Contains(w, "access_mode") {
		t.Errorf("access filter leaked without includeAccess: %s", w)
	}
	if w, _ := Where(accessOnly, true); !strings.Contains(w, "g.access_mode='restricted'") {
		t.Errorf("restricted access clause missing: %s", w)
	}
	if w, _ := Where(Parse(url.Values{"access": {"public"}}), true); !strings.Contains(w, "g.access_mode<>'restricted'") {
		t.Errorf("public access clause missing: %s", w)
	}

	for _, tc := range []struct{ health, frag string }{
		{"error", "gh.status<>'ok'"},
		{"unchecked", "NOT EXISTS (SELECT 1 FROM game_health gh WHERE gh.game_id=g.id)"},
	} {
		w, _ := Where(Parse(url.Values{"health": {tc.health}}), false)
		if !strings.Contains(w, tc.frag) {
			t.Errorf("health=%s where = %s", tc.health, w)
		}
	}
}

func TestOrder(t *testing.T) {
	cases := []struct {
		q    url.Values
		want string
	}{
		{url.Values{"sort": {"name"}, "order": {"asc"}}, "LOWER(g.name) ASC, g.id ASC"},
		{url.Values{"sort": {"name"}, "order": {"desc"}}, "LOWER(g.name) DESC, g.id DESC"},
		{url.Values{"sort": {"created"}, "order": {"asc"}}, "g.created_at ASC, LOWER(g.name) ASC, g.id ASC"},
		{url.Values{"sort": {"updated"}}, "g.updated_at DESC, LOWER(g.name) ASC, g.id ASC"},
		{url.Values{"sort": {"playtime"}}, "COALESCE(ug.playtime_seconds,0) DESC, LOWER(g.name) ASC, g.id ASC"},
		{url.Values{"sort": {"saves"}}, "COALESCE(sc.bytes,0) DESC, COALESCE(sc.cnt,0) DESC, LOWER(g.name) ASC, g.id ASC"},
		{url.Values{"sort": {"rating"}}, "CAST(ROUND(CAST(COALESCE(r.avg,0) AS NUMERIC), 2) AS REAL) DESC, COALESCE(r.cnt,0) DESC, LOWER(g.name) ASC, g.id ASC"},
	}
	for _, tc := range cases {
		if got := Order(Parse(tc.q)); got != tc.want {
			t.Errorf("Order(%v) = %q, want %q", tc.q, got, tc.want)
		}
	}
}
