package main

import (
	"runtime"
	"strings"
)

// normalizeLocalPathInput cleans path input entered by admins before it is
// resolved with filepath.Abs. On Windows, SMB shares are addressed as UNC
// paths (\server\share\... or //server/share/...) and can also be written
// with the extended \\?\UNC\ prefix; normalize them to standard UNC form so
// filepath.Abs/Clean, filepath.Rel and os.Root all see the same path. On
// other platforms SMB/CIFS shares are mounted at ordinary POSIX paths and are
// left untouched.
func normalizeLocalPathInput(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || runtime.GOOS != "windows" {
		return p
	}
	return normalizeWindowsUNCPath(p)
}

// normalizeWindowsUNCPath converts Windows UNC path variants to the canonical
// \\server\share\... spelling. Non-UNC paths (including \\?\C:\ and \\.\...
// device paths) are returned unchanged.
func normalizeWindowsUNCPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return p
	}
	low := strings.ToLower(p)
	switch {
	case strings.HasPrefix(low, `\\?\unc\`):
		p = `\\` + p[len(`\\?\unc\`):]
	case strings.HasPrefix(low, `//?/unc/`):
		p = `\\` + p[len(`//?/unc/`):]
	}
	if !isUNCPathInput(p) {
		return p
	}
	p = strings.ReplaceAll(p, "/", `\`)
	return `\\` + strings.TrimLeft(p, `\`)
}

// isUNCPathInput reports whether p is written as an SMB/UNC share path using
// either Windows backslashes or forward slashes. Device namespace paths such
// as \\?\C:\... and \\.\pipe\... are not SMB share paths.
func isUNCPathInput(p string) bool {
	low := strings.ToLower(strings.TrimSpace(p))
	for _, prefix := range []string{`\\?\`, `\\.\`, `//?/`, `//./`} {
		if strings.HasPrefix(low, prefix) {
			return false
		}
	}
	return strings.HasPrefix(low, `\\`) || strings.HasPrefix(low, `//`)
}

// isSMBLocalPath reports whether a local storage path points at an SMB/UNC
// share rather than a drive letter or POSIX path.
func isSMBLocalPath(p string) bool {
	if isUNCPathInput(p) {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(p))
	return strings.HasPrefix(low, `\\?\unc\`) || strings.HasPrefix(low, `//?/unc/`)
}
