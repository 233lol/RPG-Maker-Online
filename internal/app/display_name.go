package app

import (
	"strings"
	"unicode/utf8"
)

const displayNameMaxRunes = 50

func normalizeDisplayName(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	if utf8.RuneCountInString(name) > displayNameMaxRunes {
		return "", "显示名称不能超过 50 个字符"
	}
	return name, ""
}
