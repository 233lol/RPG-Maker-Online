package app

import (
	"strings"
	"testing"
)

func TestFormatBuildVersion(t *testing.T) {
	got := formatBuildVersion(buildMetadata{
		Version:   "1.2.3",
		Commit:    "abc123def456",
		BuildTime: "2026-01-02T03:04:05Z",
		GoVersion: "go1.27.5",
	})
	for _, want := range []string{
		"rmo 1.2.3",
		"commit: abc123def456",
		"built: 2026-01-02T03:04:05Z",
		"go: go1.27.5",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("formatBuildVersion = %q, missing %q", got, want)
		}
	}
}
