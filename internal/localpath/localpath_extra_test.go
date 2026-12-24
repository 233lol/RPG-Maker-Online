package localpath

import (
	"runtime"
	"testing"
)

func TestNormalizeInput(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"  C:\\Games\\test  ", `C:\Games\test`},
		{"  //server/share/game  ", `\\server\share\game`},
		{"\\\\?\\UNC\\server\\share\\game", `\\server\share\game`},
		{"\\\\?\\C:\\Games\\test", `\\?\C:\Games\test`},
		{"  /srv/games/  ", "/srv/games/"},
	}
	for _, tc := range cases {
		want := tc.want
		if runtime.GOOS != "windows" {
			if trimmed := trimSpace(tc.in); trimmed == "" {
				want = ""
			} else {
				want = trimmed
			}
		}
		if got := NormalizeInput(tc.in); got != want {
			t.Errorf("NormalizeInput(%q) = %q, want %q", tc.in, got, want)
		}
	}
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

func TestIsUNCPathInput(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{`\\server\share`, true},
		{`//server/share`, true},
		{`  \\server\share\game  `, true},
		{`\\?\UNC\server\share`, false},
		{`\\?\C:\Games`, false},
		{`\\.\pipe\rmo`, false},
		{`//?/C:/Games`, false},
		{`//./pipe/rmo`, false},
		{`C:\Games`, false},
		{`/srv/games`, false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsUNCPathInput(tc.in); got != tc.want {
			t.Errorf("IsUNCPathInput(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeWindowsUNCPathEmptyAndUncExtended(t *testing.T) {
	if got := NormalizeWindowsUNCPath("   "); got != "" {
		t.Errorf("blank path = %q", got)
	}
	if got := NormalizeWindowsUNCPath(`\\?\UNC\server\share\dir`); got != `\\server\share\dir` {
		t.Errorf("extended UNC = %q", got)
	}
	if got := NormalizeWindowsUNCPath(`//?/unc/server/share/dir`); got != `\\server\share\dir` {
		t.Errorf("forward extended UNC = %q", got)
	}
	if got := NormalizeInput(`\\?\UNC\server\share\dir`); runtime.GOOS == "windows" && got != `\\server\share\dir` {
		t.Errorf("NormalizeInput windows UNC = %q", got)
	}
}
