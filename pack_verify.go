package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// PackVerifyResult summarizes a structural or full integrity check of a pack.
type PackVerifyResult struct {
	Path              string `json:"path"`
	FileBytes         int64  `json:"file_bytes"`
	Entries           int    `json:"entries"`
	StoredEntries     int    `json:"stored_entries"`
	CompressedEntries int    `json:"compressed_entries"`
	DictionaryBytes   int    `json:"dictionary_bytes"`
	IndexCompressed   bool   `json:"index_compressed"`
	TotalBytes        int64  `json:"total_bytes"`
	StoredEntryBytes  int64  `json:"stored_entry_bytes"`
	Quick             bool   `json:"quick"`
}

// VerifyPackFile validates a .rmopk file's header, optional dictionary, index
// CRC, footer consistency and entry bounds. Unless quick is true, every entry
// is also decoded and its size and CRC32 are checked against the index.
func VerifyPackFile(ctx context.Context, path string, quick bool, progress func(done, total int)) (PackVerifyResult, error) {
	res := PackVerifyResult{Path: path, Quick: quick}
	src := newLocalPackSource(path)
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		return res, err
	}
	res.FileBytes = meta.Size
	if meta.Size < packHeaderSize+packFooterSize {
		return res, errPackCorrupt
	}

	hdrBytes, err := readPackRange(ctx, src, 0, packHeaderSize)
	if err != nil {
		return res, err
	}
	header, err := parsePackHeader(hdrBytes)
	if err != nil {
		return res, err
	}
	if header.IndexOffset > meta.Size || header.IndexSize > meta.Size ||
		header.IndexOffset+header.IndexSize+packFooterSize != meta.Size {
		return res, errPackCorrupt
	}

	footerBytes, err := readPackRange(ctx, src, meta.Size-packFooterSize, packFooterSize)
	if err != nil {
		return res, err
	}
	footer, err := parsePackFooter(footerBytes)
	if err != nil {
		return res, err
	}
	if footer.Version != header.Version || footer.Flags != header.Flags ||
		footer.IndexOffset != header.IndexOffset || footer.IndexSize != header.IndexSize ||
		footer.IndexRaw != header.IndexRaw || footer.IndexCRC != header.IndexCRC {
		return res, errPackCorrupt
	}

	idx, err := loadPackIndexUncached(ctx, src)
	if err != nil {
		return res, err
	}
	res.Entries = len(idx.Entries)
	res.DictionaryBytes = len(idx.Dict)
	res.IndexCompressed = header.Flags&packFlagIndexZstd != 0
	res.StoredEntries = 0
	res.CompressedEntries = 0
	res.TotalBytes = 0
	res.StoredEntryBytes = 0
	for i := range idx.Entries {
		e := &idx.Entries[i]
		if e.Method == packMethodZstd || e.Method == packMethodZstdChunked {
			res.CompressedEntries++
		} else {
			res.StoredEntries++
		}
		res.TotalBytes += e.Size
		res.StoredEntryBytes += e.CompSize
	}
	if quick {
		return res, nil
	}

	entries := idx.Entries
	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers > len(entries) {
		workers = len(entries)
	}
	if workers < 1 {
		workers = 1
	}
	type verifyResult struct {
		idx int
		err error
	}
	jobs := make(chan int)
	results := make(chan verifyResult, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				err := verifyPackEntry(ctx, src, idx, &entries[i])
				results <- verifyResult{idx: i, err: err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for i := range entries {
			if ctx.Err() != nil {
				return
			}
			jobs <- i
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()
	// Report progress in index order even though workers finish out of order,
	// and keep the lowest-index failure for deterministic error reporting.
	pending := make(map[int]error, workers)
	next := 0
	failIdx := -1
	var failErr error
	recordFailure := func(i int, err error) {
		canceled := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		if canceled {
			if failIdx < 0 {
				failIdx, failErr = i, err
			}
			return
		}
		prevCanceled := failIdx >= 0 && (errors.Is(failErr, context.Canceled) || errors.Is(failErr, context.DeadlineExceeded))
		if failIdx < 0 || prevCanceled || i < failIdx {
			failIdx, failErr = i, err
		}
	}
	for r := range results {
		pending[r.idx] = r.err
		if r.err != nil {
			recordFailure(r.idx, r.err)
		}
		for {
			err, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			if err != nil {
				break
			}
			if progress != nil {
				progress(next+1, len(entries))
			}
			next++
		}
	}
	if failIdx >= 0 {
		if (errors.Is(failErr, context.Canceled) || errors.Is(failErr, context.DeadlineExceeded)) && ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("%w: entry %q: %v", errPackCorrupt, entries[failIdx].Name, failErr)
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, nil
}

func verifyPackEntry(ctx context.Context, src packSource, idx *packIndex, e *packEntry) error {
	rc, err := src.OpenRange(ctx, e.Offset, e.CompSize)
	if err != nil {
		return err
	}
	defer rc.Close()
	hash := crc32.NewIEEE()
	var n int64
	switch e.Method {
	case packMethodStore:
		if e.CompSize != e.Size {
			return errors.New("stored size mismatch")
		}
		n, err = io.Copy(hash, rc)
		if err != nil {
			return err
		}
	case packMethodZstd:
		var dict []byte
		if idx != nil {
			dict = idx.Dict
		}
		dec, err := zstd.NewReader(rc, packZstdDecoderOptions(dict)...)
		if err != nil {
			return err
		}
		n, err = io.Copy(hash, dec)
		dec.Close()
		if err != nil {
			return err
		}
	case packMethodZstdChunked:
		var dict []byte
		if idx != nil {
			dict = idx.Dict
		}
		cr, err := newPackChunkedReader(rc, e.CompSize, e.Size, dict)
		if err != nil {
			return err
		}
		n, err = io.Copy(hash, cr)
		cr.Close()
		if err != nil {
			return err
		}
	default:
		return errPackCorrupt
	}
	if n != e.Size {
		return fmt.Errorf("size mismatch: got %d, want %d", n, e.Size)
	}
	if hash.Sum32() != e.CRC32 {
		return fmt.Errorf("CRC32 mismatch: got %08x, want %08x", hash.Sum32(), e.CRC32)
	}
	return nil
}

func runPackVerifyCLI(args []string) int {
	fs := flag.NewFlagSet("pack verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: rmo pack verify <file.rmopk> [-quick] [-json]\n\n")
		fmt.Fprintf(os.Stderr, "Validate a .rmopk file's header, index, footer and (unless -quick) every entry's size and CRC32.\n\n")
		fs.PrintDefaults()
	}
	var quick, jsonOut bool
	fs.BoolVar(&quick, "quick", false, "only validate headers, index structure, footer and entry bounds (skip decoding entries)")
	fs.BoolVar(&jsonOut, "json", false, "print verification result as JSON")
	// Accept flags both before and after the path (e.g. `verify file -quick`).
	var flagArgs, positional []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
		} else {
			positional = append(positional, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "pack verify: exactly one .rmopk file is required")
		fs.Usage()
		return 2
	}
	path := positional[0]
	res, err := VerifyPackFile(context.Background(), path, quick, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack verify failed: %v\n", err)
		return 1
	}
	if jsonOut {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	fmt.Printf("verified %s\n", path)
	fmt.Printf("  entries: %d (stored %d, zstd %d), original: %d bytes, stored entries: %d bytes\n",
		res.Entries, res.StoredEntries, res.CompressedEntries, res.TotalBytes, res.StoredEntryBytes)
	fmt.Printf("  index: %s, dictionary: %d bytes, file: %d bytes\n",
		map[bool]string{true: "zstd", false: "uncompressed"}[res.IndexCompressed], res.DictionaryBytes, res.FileBytes)
	if res.Quick {
		fmt.Println("  mode: quick (entry payloads not decoded)")
	} else {
		fmt.Println("  all entry sizes and CRC32 checksums verified")
	}
	return 0
}
