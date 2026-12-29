// Package savepath validates relative save-file names accepted by the manager API.
package savepath

import (
	"regexp"
	"strings"
)

var saveNameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,127}$`)

// ValidSaveName reports whether name is a safe relative path under a game's
// save directory.
func ValidSaveName(name string) bool {
	if name == "" || len(name) > 512 || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	segments := strings.Split(name, "/")
	if len(segments) > 8 {
		return false
	}
	for _, seg := range segments {
		if seg == "." || seg == ".." || !saveNameRe.MatchString(seg) {
			return false
		}
	}
	return true
}
