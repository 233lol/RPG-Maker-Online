package app

import (
	"bytes"
	"context"
	"hash/crc32"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Lightweight tar header scanner for direct .tar indexing. It parses the
// subset needed for USTAR/PAX/GNU regular files without allocating an
// archive/tar.Header per entry, while still validating checksums and skipping
// file payloads through tarWindowReader.Seek.

const (
	tarBlockSize           = 512
	tarMaxSpecialFileBytes = 1 << 20
)

type tarScanner struct {
	window        *tarWindowReader
	meta          packSourceMeta
	entriesByName map[string]packEntry
	hashBuf       []byte

	paxPath     string
	paxSize     int64
	paxHasSize  bool
	paxMtime    int64
	paxHasMtime bool
	gnuLongName string
}

func loadTarIndexUncachedFromWindow(ctx context.Context, window *tarWindowReader, meta packSourceMeta) (*packIndex, error) {
	scanner := &tarScanner{
		window:        window,
		meta:          meta,
		entriesByName: make(map[string]packEntry, 256),
	}
	if err := scanner.scan(ctx); err != nil {
		return nil, err
	}
	if len(scanner.entriesByName) == 0 {
		return nil, errPackFormat
	}
	entries := make([]packEntry, 0, len(scanner.entriesByName))
	var nameBytes int64
	for _, e := range scanner.entriesByName {
		entries = append(entries, e)
		nameBytes += int64(len(e.Name))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	rawBytes := int64(len(entries))*64 + nameBytes
	if rawBytes < 1 {
		rawBytes = 1
	}
	return &packIndex{Entries: entries, Meta: meta, RawBytes: rawBytes}, nil
}

func (s *tarScanner) scan(ctx context.Context) error {
	var block [tarBlockSize]byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(s.window, block[:])
		if err != nil {
			if n == 0 && err == io.EOF {
				return nil
			}
			return errPackCorrupt
		}
		if isZeroTarBlock(block[:]) {
			n2, err2 := io.ReadFull(s.window, block[:])
			if err2 == io.EOF && n2 == 0 {
				return nil
			}
			if err2 != nil {
				return errPackCorrupt
			}
			if isZeroTarBlock(block[:]) {
				return nil
			}
			return errPackCorrupt
		}
		if err := validateTarHeaderChecksum(block[:]); err != nil {
			return err
		}
		name := tarCString(block[0:100])
		size, err := parseTarNumeric(block[124:136])
		if err != nil {
			return errPackCorrupt
		}
		modTime, err := parseTarNumeric(block[136:148])
		if err != nil {
			return errPackCorrupt
		}
		typeflag := block[156]
		magic := string(block[257:263])
		version := string(block[263:265])
		isUSTAR := magic == "ustar\x00"
		_ = version
		if isUSTAR {
			if prefix := tarCString(block[345:500]); prefix != "" {
				name = prefix + "/" + name
			}
		}
		switch typeflag {
		case 'x': // local PAX extended header for the next entry
			data, err := s.readSpecialData(size)
			if err != nil {
				return err
			}
			if err := s.parsePAX(data); err != nil {
				return err
			}
			continue
		case 'g': // global PAX header; skip payload without applying path changes
			if _, err := s.readSpecialData(size); err != nil {
				return err
			}
			continue
		case 'L': // GNU long name
			data, err := s.readSpecialData(size)
			if err != nil {
				return err
			}
			s.gnuLongName = strings.TrimRight(string(data), "\x00")
			continue
		case 'K': // GNU long link target (not used for regular file indexing)
			if _, err := s.readSpecialData(size); err != nil {
				return err
			}
			continue
		}

		if s.paxPath != "" {
			name = s.paxPath
		}
		if s.paxHasSize {
			size = s.paxSize
		}
		if s.paxHasMtime {
			modTime = s.paxMtime
		}
		if s.gnuLongName != "" {
			name = s.gnuLongName
		}
		s.paxPath = ""
		s.paxHasSize = false
		s.paxHasMtime = false
		s.gnuLongName = ""

		if size < 0 {
			return errPackCorrupt
		}
		regular := typeflag == '0' || (typeflag == 0 && !strings.HasSuffix(name, "/"))
		dataOff := s.window.pos
		if dataOff < 0 || dataOff > s.meta.Size || size > s.meta.Size-dataOff {
			return errPackCorrupt
		}
		if regular {
			clean, ok := normalizePackEntryName(name)
			if ok && !skipPackArchivePath(clean) {
				s.hashBuf = s.hashBuf[:0]
				s.hashBuf = append(s.hashBuf, s.meta.ETag...)
				s.hashBuf = append(s.hashBuf, '|')
				s.hashBuf = append(s.hashBuf, clean...)
				s.hashBuf = append(s.hashBuf, '|')
				s.hashBuf = strconv.AppendInt(s.hashBuf, size, 10)
				s.entriesByName[clean] = packEntry{
					Name:     clean,
					Method:   packMethodStore,
					Offset:   dataOff,
					CompSize: size,
					Size:     size,
					CRC32:    crc32.ChecksumIEEE(s.hashBuf),
					ModTime:  modTime,
				}
			}
		}
		next := dataOff + size
		if pad := (tarBlockSize - size%tarBlockSize) % tarBlockSize; pad > 0 {
			next += pad
		}
		if next > s.meta.Size {
			next = s.meta.Size
		}
		if _, err := s.window.Seek(next, io.SeekStart); err != nil {
			return errPackCorrupt
		}
	}
}

func (s *tarScanner) readSpecialData(size int64) ([]byte, error) {
	if size < 0 || size > tarMaxSpecialFileBytes {
		return nil, errPackCorrupt
	}
	dataOff := s.window.pos
	if dataOff < 0 || dataOff > s.meta.Size || size > s.meta.Size-dataOff {
		return nil, errPackCorrupt
	}
	data := make([]byte, size)
	if size > 0 {
		if _, err := io.ReadFull(s.window, data); err != nil {
			return nil, errPackCorrupt
		}
	}
	next := dataOff + size
	if pad := (tarBlockSize - size%tarBlockSize) % tarBlockSize; pad > 0 {
		next += pad
	}
	if next > s.meta.Size {
		next = s.meta.Size
	}
	if _, err := s.window.Seek(next, io.SeekStart); err != nil {
		return nil, errPackCorrupt
	}
	return data, nil
}

func (s *tarScanner) parsePAX(data []byte) error {
	for pos := 0; pos < len(data); {
		sp := bytes.IndexByte(data[pos:], ' ')
		if sp <= 0 {
			return errPackCorrupt
		}
		length, err := strconv.Atoi(string(data[pos : pos+sp]))
		if err != nil || length <= sp+2 || pos+length > len(data) {
			return errPackCorrupt
		}
		end := pos + length
		if data[end-1] != '\n' {
			return errPackCorrupt
		}
		record := data[pos+sp+1 : end-1]
		eq := bytes.IndexByte(record, '=')
		if eq <= 0 {
			return errPackCorrupt
		}
		key, value := record[:eq], record[eq+1:]
		switch string(key) {
		case "path":
			s.paxPath = string(value)
		case "size":
			n, err := strconv.ParseInt(string(value), 10, 64)
			if err != nil || n < 0 {
				return errPackCorrupt
			}
			s.paxSize, s.paxHasSize = n, true
		case "mtime":
			seconds, _, _ := strings.Cut(string(value), ".")
			n, err := strconv.ParseInt(seconds, 10, 64)
			if err != nil {
				return errPackCorrupt
			}
			s.paxMtime, s.paxHasMtime = n, true
		}
		pos = end
	}
	return nil
}

func isZeroTarBlock(block []byte) bool {
	for _, b := range block {
		if b != 0 {
			return false
		}
	}
	return true
}

func tarCString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func validateTarHeaderChecksum(block []byte) error {
	value, ok := parseTarOctalField(block[148:156])
	if !ok {
		return errPackCorrupt
	}
	var unsigned, signed int64
	for i, b := range block[:tarBlockSize] {
		if i >= 148 && i < 156 {
			b = ' '
		}
		unsigned += int64(b)
		signed += int64(int8(b))
	}
	if value != unsigned && value != signed {
		return errPackCorrupt
	}
	return nil
}

func parseTarOctalField(b []byte) (int64, bool) {
	start, end := 0, len(b)
	for start < end && (b[start] == ' ' || b[start] == 0) {
		start++
	}
	for end > start && (b[end-1] == ' ' || b[end-1] == 0) {
		end--
	}
	if start == end {
		return 0, true
	}
	var x uint64
	for _, c := range b[start:end] {
		if c < '0' || c > '7' {
			return 0, false
		}
		if x>>61 != 0 {
			return 0, false
		}
		x = x<<3 | uint64(c-'0')
	}
	if x > uint64(^uint64(0)>>1) {
		return 0, false
	}
	return int64(x), true
}

func parseTarNumeric(b []byte) (int64, error) {
	if len(b) > 0 && b[0]&0x80 != 0 {
		var inv byte
		if b[0]&0x40 != 0 {
			inv = 0xff
		}
		var x uint64
		for i, c := range b {
			c ^= inv
			if i == 0 {
				c &= 0x7f
			}
			if x>>56 != 0 {
				return 0, errPackCorrupt
			}
			x = x<<8 | uint64(c)
		}
		if x>>63 != 0 {
			return 0, errPackCorrupt
		}
		if inv == 0xff {
			return ^int64(x), nil
		}
		return int64(x), nil
	}
	x, ok := parseTarOctalField(b)
	if !ok {
		return 0, errPackCorrupt
	}
	return x, nil
}
