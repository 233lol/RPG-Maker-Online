//go:build linux && (amd64 || arm64)

package main

import (
	"os"
	"syscall"
)

const realBenchFadviseDontNeed = 4 // POSIX_FADV_DONTNEED

func realBenchSync() {
	syscall.Sync()
}

func realBenchDropCache(path string, offset, length int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if offset < 0 {
		offset = 0
	}
	if length <= 0 || offset+length > st.Size() {
		length = st.Size() - offset
	}
	if length <= 0 {
		return nil
	}
	// btrfs may keep large folios in page cache; drop an aligned 8 MiB window
	// covering the requested bytes instead of a sub-folio range.
	const align = int64(8 << 20)
	start := offset &^ (align - 1)
	end := (offset + length + align - 1) &^ (align - 1)
	if end > st.Size() {
		end = st.Size()
	}
	_, _, errno := syscall.Syscall6(
		syscall.SYS_FADVISE64,
		f.Fd(),
		uintptr(start),
		uintptr(end-start),
		realBenchFadviseDontNeed,
		0, 0,
	)
	if errno != 0 {
		return errno
	}
	return nil
}
