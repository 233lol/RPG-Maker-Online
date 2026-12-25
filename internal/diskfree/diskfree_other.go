//go:build !(linux || darwin || freebsd || openbsd || netbsd || dragonfly || windows)

package diskfree

func FreeBytes(path string) (uint64, bool) {
	return 0, false
}
