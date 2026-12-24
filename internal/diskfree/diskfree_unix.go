//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package diskfree

import "syscall"

func FreeBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	if st.Bavail <= 0 || st.Bsize <= 0 {
		return 0, true
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}
