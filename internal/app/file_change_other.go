//go:build !linux

package app

import (
	"os"
	"time"
)

// fileChangeTime is only wired up on Linux; other platforms keep the
// historical mtime+size ETag behavior.
func fileChangeTime(info os.FileInfo) time.Time {
	return time.Time{}
}
