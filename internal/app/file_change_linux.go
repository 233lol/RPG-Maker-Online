//go:build linux

package app

import (
	"os"
	"syscall"
	"time"
)

// fileChangeTime returns the inode change time on Linux. Unlike mtime it also
// changes when a file's content is overwritten and the caller restores mtime
// with utimes, which makes it suitable for cache/ETag validation.
func fileChangeTime(info os.FileInfo) time.Time {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return time.Time{}
	}
	return time.Unix(st.Ctim.Sec, st.Ctim.Nsec)
}
