//go:build !(linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package main

func diskFreeBytes(path string) (uint64, bool) {
	return 0, false
}
