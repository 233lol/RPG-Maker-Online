package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCanonicalPathNormalizesUNCOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows UNC path normalization")
	}
	cases := []string{
		`\\192.168.1.5\Disk1\test\`,
		`//192.168.1.5/Disk1/test`,
		`\\?\UNC\192.168.1.5\Disk1\test`,
	}
	for _, in := range cases {
		got, err := canonicalPath(in)
		if err != nil {
			t.Fatalf("canonicalPath(%q): %v", in, err)
		}
		if got != `\\192.168.1.5\Disk1\test` {
			t.Errorf("canonicalPath(%q) = %q", in, got)
		}
	}
}

func TestScanAcceptsSMBSourceAlias(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "smb", "path": filepath.Dir(env.gameDir)}),
		[]*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("smb source scan status=%d body=%s", res.StatusCode, body)
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(body), &scan); err != nil {
		t.Fatalf("decode smb source scan: %v", err)
	}
	if len(scan.Candidates) != 1 || !scan.Candidates[0].Already || scan.Candidates[0].Engine != "mv" {
		t.Fatalf("unexpected smb source scan candidates: %+v", scan.Candidates)
	}
}

func TestNormalizeWindowsUNCPath(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`\\192.168.1.5\Disk1\test`, `\\192.168.1.5\Disk1\test`},
		{`//192.168.1.5/Disk1/test`, `\\192.168.1.5\Disk1\test`},
		{`\\?\UNC\192.168.1.5\Disk1\test`, `\\192.168.1.5\Disk1\test`},
		{`//?/UNC/192.168.1.5/Disk1/test`, `\\192.168.1.5\Disk1\test`},
		{`\\\\192.168.1.5\Disk1\test`, `\\192.168.1.5\Disk1\test`},
		{`\\?\C:\Games\test`, `\\?\C:\Games\test`},
		{`\\.\pipe\rmo`, `\\.\pipe\rmo`},
		{`C:\Games\test`, `C:\Games\test`},
		{`/srv/games`, `/srv/games`},
		{`  \\192.168.1.5\Disk1\test  `, `\\192.168.1.5\Disk1\test`},
	}
	for _, tc := range cases {
		if got := normalizeWindowsUNCPath(tc.in); got != tc.want {
			t.Errorf("normalizeWindowsUNCPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsSMBLocalPath(t *testing.T) {
	trueCases := []string{`\\192.168.1.5\Disk1\test`, `//server/share/games`, `\\?\UNC\server\share`}
	for _, p := range trueCases {
		if !isSMBLocalPath(p) {
			t.Errorf("isSMBLocalPath(%q) = false, want true", p)
		}
	}
	falseCases := []string{"", `C:\Games`, `/srv/games`, `\\?\C:\Games`, `\\.\pipe\rmo`}
	for _, p := range falseCases {
		if isSMBLocalPath(p) {
			t.Errorf("isSMBLocalPath(%q) = true, want false", p)
		}
	}
}

func TestLocalStorageErrorClassification(t *testing.T) {
	if err := localStorageFileError(fs.ErrNotExist); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing file error = %v, want errGameFileNotFound", err)
	}
	if err := localStorageFileError(errors.New("network share offline")); !errors.Is(err, errStorageUnavailable) {
		t.Fatalf("backend failure = %v, want errStorageUnavailable", err)
	}
}

func copyTestTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		t.Fatalf("copy fixture to SMB share: %v", err)
	}
}

// TestSMBSharedGameFlow exercises an OS-mounted SMB/UNC share the same way as
// a local library: scan, register, serve assets, refresh metadata, import
// desktop saves and convert the directory to a .rmopk pack. It is skipped
// unless RMO_TEST_SMB_PATH points to an accessible directory on the share.
func TestSMBSharedGameFlow(t *testing.T) {
	smbRoot := strings.TrimSpace(os.Getenv("RMO_TEST_SMB_PATH"))
	if smbRoot == "" {
		t.Skip("set RMO_TEST_SMB_PATH to an accessible SMB/UNC share directory")
	}
	root, err := canonicalPath(smbRoot)
	if err != nil {
		t.Fatalf("resolve RMO_TEST_SMB_PATH %q: %v", smbRoot, err)
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		t.Fatalf("RMO_TEST_SMB_PATH %q is not an accessible directory: %v", root, err)
	}
	base, err := os.MkdirTemp(root, "rmo-smb-it-")
	if err != nil {
		t.Fatalf("create test directory on SMB share: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	env := newTestEnv(t)
	smbGameDir := filepath.Join(base, "FixtureSMB")
	copyTestTree(t, env.gameDir, smbGameDir)
	env.setupAndRegister()

	cookie := []*http.Cookie{env.cookie}
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	scanRequest := func(path string) []GameCandidate {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
			jsonBody(t, map[string]string{"source": "smb", "path": path}), cookie, headers)
		body := readBody(t, res)
		if res.StatusCode != 200 {
			t.Fatalf("SMB scan status=%d body=%s", res.StatusCode, body)
		}
		var scan struct {
			Candidates []GameCandidate `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(body), &scan); err != nil {
			t.Fatalf("decode SMB scan: %v", err)
		}
		return scan.Candidates
	}

	cands := scanRequest(base)
	if len(cands) != 1 || cands[0].Engine != "mv" || cands[0].Path != smbGameDir {
		t.Fatalf("SMB scan candidates = %+v, want %s", cands, smbGameDir)
	}
	if runtime.GOOS == "windows" {
		// Forward-slash UNC input must normalize to the same canonical path.
		slashCands := scanRequest(strings.ReplaceAll(base, `\`, `/`))
		if len(slashCands) != 1 || slashCands[0].Path != smbGameDir {
			t.Fatalf("forward-slash UNC scan candidates = %+v, want %s", slashCands, smbGameDir)
		}
	}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"paths": []string{smbGameDir}}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("SMB register status=%d body=%s", res.StatusCode, body)
	}
	var reg struct {
		Added  []Game              `json:"added"`
		Failed []map[string]string `json:"failed"`
	}
	if err := json.Unmarshal([]byte(body), &reg); err != nil {
		t.Fatalf("decode SMB register: %v", err)
	}
	if len(reg.Added) != 1 || len(reg.Failed) != 0 {
		t.Fatalf("SMB register result: %s", body)
	}
	g := reg.Added[0]
	if normalizeStorageKind(g.StorageKind) != storageKindLocal() || g.RootPath != smbGameDir {
		t.Fatalf("registered SMB game = %+v", g)
	}

	// Admin game list marks the SMB-backed local game without exposing paths to
	// regular players.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, cookie, nil)
	listBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(listBody, `"smb":true`) {
		t.Fatalf("admin game list missing smb flag: status=%d body=%s", res.StatusCode, listBody)
	}

	gfs, err := env.app.gameStorageFor(g)
	if err != nil {
		t.Fatalf("storage for SMB game: %v", err)
	}
	index, err := gfs.ReadFile(context.Background(), joinGameRel(gameWebPrefix(g), "index.html"), 0)
	if err != nil || !bytes.Contains(index, []byte("Fixture")) {
		t.Fatalf("read SMB index: len=%d err=%v", len(index), err)
	}

	env.game = g
	_, rtCookie := env.launchRuntime()
	host := g.Key + ".localhost"
	res = env.request(http.MethodGet, host, "/index.html", nil, []*http.Cookie{rtCookie}, nil)
	page := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(page, "/_rmo/runtime.js") {
		t.Fatalf("SMB game index status=%d body=%s", res.StatusCode, page)
	}
	res = env.request(http.MethodGet, host, "/js/rpg_core.js", nil, []*http.Cookie{rtCookie}, nil)
	asset := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(asset, "RPGMAKER_NAME") {
		t.Fatalf("SMB game asset status=%d body=%s", res.StatusCode, asset)
	}

	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/refresh", nil, cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("SMB refresh status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/import-local-saves", nil, cookie, headers)
	importBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(importBody, "file9.rpgsave") {
		t.Fatalf("SMB local save import status=%d body=%s", res.StatusCode, importBody)
	}

	out := filepath.Join(t.TempDir(), "smb.rmopk")
	packRes, err := PackToFile(context.Background(), smbGameDir, out, packBuildOptions{Write: packWriteOptions{Compress: "auto"}})
	if err != nil || packRes.Files == 0 {
		t.Fatalf("pack SMB game: files=%d err=%v", packRes.Files, err)
	}
}
