package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestAPIErrorCodesAndLocalization(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/users", nil, nil, map[string]string{"Accept-Language": "en-US,en;q=0.9"})
	if res.StatusCode != 401 {
		t.Fatalf("unauthorized status = %d", res.StatusCode)
	}
	var enResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(res.Body).Decode(&enResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if enResp.Error != "Not signed in or session expired" || enResp.Code == "" {
		t.Fatalf("english error response = %+v", enResp)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users", nil, nil, map[string]string{"Accept-Language": "zh-CN"})
	var zhResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(res.Body).Decode(&zhResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if zhResp.Error != "未登录或登录已过期" || zhResp.Code != enResp.Code {
		t.Fatalf("localized responses differ: zh=%+v en=%+v", zhResp, enResp)
	}

	// A validation error with a dynamic suffix keeps the translated prefix.
	admin, _ := env.store.GetUserByUsername("admin")
	_ = admin
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/review",
		jsonBody(t, map[string]any{"rating": 9, "comment": ""}), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost", "Accept-Language": "en"})
	var valResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(res.Body).Decode(&valResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 || valResp.Error != "Rating must be 1-5 stars" || valResp.Code == "" {
		t.Fatalf("validation error response status=%d %+v", res.StatusCode, valResp)
	}
}

func TestAllWriteErrorMessagesHaveCatalogEntries(t *testing.T) {
	// Spot-check representative messages with dynamic values/prefixes.
	cases := map[string]string{
		"保存失败：file1.rpgsave":         "Save failed: file1.rpgsave",
		"超出账号存储配额，无法导入：file1":        "Storage quota exceeded; cannot import: file1",
		"存档文件过大：file1.rpgsave":       "Save file is too large: file1.rpgsave",
		"存档版本已变化，请刷新后重试":             "The save version has changed; refresh and retry",
		"用户名需为 3-32 位字母、数字、下划线、横线或点": "Username must be 3-32 characters: letters, digits, underscore, hyphen or dot",
	}
	for zh, want := range cases {
		_, en := localizeError(zh)
		if en != want {
			t.Errorf("localizeError(%q) = %q, want %q", zh, en, want)
		}
	}
}

func TestLiteralWriteErrorMessagesHaveEnglishTranslations(t *testing.T) {
	// Every literal/prefix passed to writeError must be localizable. This keeps
	// the English catalog in sync as new handlers add validation messages.
	literalRe := regexp.MustCompile(`writeError\(w,\s*\d+,\s*"((?:[^"\\]|\\.)*)"\s*(?:\)|\+)`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range literalRe.FindAllStringSubmatch(string(src), -1) {
			quoted := `"` + m[1] + `"`
			msg, err := strconv.Unquote(quoted)
			if err != nil {
				t.Fatalf("%s: unquote %s: %v", name, quoted, err)
			}
			checked++
			if _, en := localizeError(msg); en == "" {
				missing = append(missing, name+": "+msg)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no literal writeError calls found to validate")
	}
	if len(missing) > 0 {
		t.Fatalf("missing English error translations:\n%s", strings.Join(missing, "\n"))
	}
}
