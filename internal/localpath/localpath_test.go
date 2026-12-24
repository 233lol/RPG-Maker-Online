package localpath

import "testing"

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
		if got := NormalizeWindowsUNCPath(tc.in); got != tc.want {
			t.Errorf("NormalizeWindowsUNCPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsSMBLocalPath(t *testing.T) {
	trueCases := []string{`\\192.168.1.5\Disk1\test`, `//server/share/games`, `\\?\UNC\server\share`}
	for _, p := range trueCases {
		if !IsSMBLocalPath(p) {
			t.Errorf("IsSMBLocalPath(%q) = false, want true", p)
		}
	}
	falseCases := []string{"", `C:\Games`, `/srv/games`, `\\?\C:\Games`, `\\.\pipe\rmo`}
	for _, p := range falseCases {
		if IsSMBLocalPath(p) {
			t.Errorf("IsSMBLocalPath(%q) = true, want false", p)
		}
	}
}
