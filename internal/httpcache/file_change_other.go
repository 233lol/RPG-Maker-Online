//go:build !linux

package httpcache

import (
	"os"
	"time"
)

// FileChangeTime is only wired up on Linux; other platforms keep the
// historical mtime+size ETag behavior.
func FileChangeTime(info os.FileInfo) time.Time {
	return time.Time{}
}
