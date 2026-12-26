package app

import (
	"strconv"
	"strings"
)

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// gameMetadataAuditDetail summarizes which editable metadata fields changed,
// including old and new values (truncated for long text fields).
func gameMetadataAuditDetail(before, after Game, localizedChanged, sourcePageChanged bool) string {
	parts := []string{}
	add := func(label, oldVal, newVal string) {
		if oldVal == newVal {
			return
		}
		parts = append(parts, label+"："+strconv.Quote(truncateRunes(oldVal, 60))+" → "+strconv.Quote(truncateRunes(newVal, 60)))
	}
	add("名称", before.Name, after.Name)
	add("简介", before.Description, after.Description)
	add("标签", before.Tags, after.Tags)
	add("开发商", before.Developer, after.Developer)
	add("发行商", before.Publisher, after.Publisher)
	add("发行日期", before.ReleaseDate, after.ReleaseDate)
	add("来源链接", before.SourceURL, after.SourceURL)
	if before.Enabled != after.Enabled {
		parts = append(parts, "启用："+strconv.FormatBool(before.Enabled)+" → "+strconv.FormatBool(after.Enabled))
	}
	if localizedChanged {
		parts = append(parts, "本地化标签已更新")
	}
	if sourcePageChanged {
		parts = append(parts, "来源页面已更新")
	}
	return strings.Join(parts, "；")
}
