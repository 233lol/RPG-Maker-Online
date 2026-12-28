package app

import (
	"errors"
	"math"
	"net/http"
	"path/filepath"
	"strings"

	"rpgmaker-online/internal/diskfree"
)

// DiskStatus reports free space for the data directory against the configured
// reserve. It is included in the admin overview so operators can react before
// writes start failing.
type DiskStatus struct {
	Checked      bool  `json:"checked"`
	FreeBytes    int64 `json:"free_bytes"`
	MinFreeBytes int64 `json:"min_free_bytes"`
	Low          bool  `json:"low"`
}

var errDiskSpaceLow = errors.New("insufficient disk space")

func (c Config) minFreeDiskBytes() int64 {
	mb := c.MinFreeDiskMB
	if mb <= 0 {
		return 0
	}
	if mb > 1<<30 {
		mb = 1 << 30
	}
	return int64(mb) << 20
}

// diskFreeBytesFor queries the nearest existing ancestor so callers can check
// directories before creating them.
func diskFreeBytesFor(dir string) (uint64, bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "."
	}
	for i := 0; i < 8; i++ {
		if free, ok := diskfree.FreeBytes(dir); ok {
			return free, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return 0, false
}

func (a *App) diskStatus() DiskStatus {
	minBytes := a.cfg.minFreeDiskBytes()
	st := DiskStatus{MinFreeBytes: minBytes}
	free, ok := diskFreeBytesFor(a.cfg.DataDir)
	if !ok {
		return st
	}
	st.Checked = true
	if free > math.MaxInt64 {
		st.FreeBytes = math.MaxInt64
	} else {
		st.FreeBytes = int64(free)
	}
	st.Low = minBytes > 0 && free < uint64(minBytes)
	return st
}

func (a *App) ensureDiskSpaceAt(dir string, need int64) error {
	if need < 0 {
		need = 0
	}
	minBytes := a.cfg.minFreeDiskBytes()
	if minBytes == 0 && need == 0 {
		return nil
	}
	free, ok := diskFreeBytesFor(dir)
	if !ok {
		return nil // platform/filesystem does not expose free space
	}
	if need > math.MaxInt64-minBytes {
		return errDiskSpaceLow
	}
	if free < uint64(minBytes+need) {
		return errDiskSpaceLow
	}
	return nil
}

// checkDiskSpace rejects a write when the data directory would fall below the
// configured reserve plus the expected size of the incoming data.
func (a *App) checkDiskSpace(w http.ResponseWriter, dir string, need int64) bool {
	if err := a.ensureDiskSpaceAt(dir, need); err != nil {
		writeError(w, http.StatusInsufficientStorage, "服务器磁盘空间不足，请清理空间后重试")
		return false
	}
	return true
}

func requestContentLengthNeed(r *http.Request) int64 {
	if r == nil || r.ContentLength < 0 {
		return 0
	}
	return r.ContentLength
}

// diskLimitedUploadBytes bounds an upload by both the configured protocol
// limit and the bytes currently available above the disk reserve. This also
// protects chunked/unknown-length streams for which maxAllowed is the only
// prior limit.
func (a *App) diskLimitedUploadBytes(dir string, maxAllowed int64) int64 {
	if maxAllowed < 0 {
		maxAllowed = 0
	}
	minBytes := a.cfg.minFreeDiskBytes()
	if minBytes == 0 {
		return maxAllowed
	}
	free, ok := diskFreeBytesFor(dir)
	if !ok {
		return maxAllowed
	}
	if free <= uint64(minBytes) {
		return 0
	}
	room := free - uint64(minBytes)
	if room > math.MaxInt64 {
		return maxAllowed
	}
	if int64(room) < maxAllowed {
		return int64(room)
	}
	return maxAllowed
}
