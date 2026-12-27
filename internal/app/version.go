package app

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// Build metadata. Release builds can override these with:
//
//	go build -ldflags "-X rpgmaker-online/internal/app.Version=1.2.3 -X rpgmaker-online/internal/app.Commit=abc123 -X rpgmaker-online/internal/app.BuildTime=2026-01-01T00:00:00Z"
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

type buildMetadata struct {
	Version   string
	Commit    string
	BuildTime string
	GoVersion string
}

func currentBuildInfo() buildMetadata {
	info := buildMetadata{Version: Version, Commit: Commit, BuildTime: BuildTime, GoVersion: runtime.Version()}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if (info.Version == "" || info.Version == "dev") && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			info.Version = bi.Main.Version
		}
		if info.Commit == "unknown" {
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" && s.Value != "" {
					info.Commit = s.Value
					if len(info.Commit) > 12 {
						info.Commit = info.Commit[:12]
					}
					break
				}
			}
		}
	}
	return info
}

func formatBuildVersion(info buildMetadata) string {
	return fmt.Sprintf("rmo %s\ncommit: %s\nbuilt: %s\ngo: %s\n", info.Version, info.Commit, info.BuildTime, info.GoVersion)
}
