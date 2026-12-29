package packfmt

import (
	"bytes"
	"io"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func FuzzParseHeader(f *testing.F) {
	valid := EncodeHeader(Header{
		Version:     FormatVersion,
		Flags:       FlagIndexZstd,
		IndexOffset: HeaderSize,
		IndexSize:   16,
		IndexRaw:    16,
		IndexCRC:    0x12345678,
		DictSize:    0,
		DictCRC:     0,
	})
	f.Add(valid)
	f.Add([]byte{})
	f.Add(make([]byte, HeaderSize))
	f.Add(make([]byte, HeaderSize-1))
	f.Fuzz(func(t *testing.T, data []byte) {
		h, err := ParseHeader(data)
		if err != nil {
			return
		}
		if h.Version != FormatVersion {
			t.Fatalf("accepted header with version %d", h.Version)
		}
		if int64(HeaderSize)+int64(h.DictSize) > h.IndexOffset {
			t.Fatalf("accepted header with overlapping data/index: %+v", h)
		}
		round, err := ParseHeader(EncodeHeader(h))
		if err != nil || round != h {
			t.Fatalf("header round trip = %+v, %v; want %+v", round, err, h)
		}
	})
}

func FuzzParseFooter(f *testing.F) {
	valid := EncodeFooter(Footer{
		Version:     FormatVersion,
		Flags:       FlagIndexZstd,
		IndexOffset: HeaderSize,
		IndexSize:   16,
		IndexRaw:    16,
		IndexCRC:    0x12345678,
	})
	f.Add(valid)
	f.Add([]byte{})
	f.Add(make([]byte, FooterSize))
	f.Add(make([]byte, FooterSize-1))
	f.Fuzz(func(t *testing.T, data []byte) {
		footer, err := ParseFooter(data)
		if err != nil {
			return
		}
		if footer.Version != FormatVersion {
			t.Fatalf("accepted footer with version %d", footer.Version)
		}
		round, err := ParseFooter(EncodeFooter(footer))
		if err != nil || round != footer {
			t.Fatalf("footer round trip = %+v, %v; want %+v", round, err, footer)
		}
	})
}

func FuzzParseIndex(f *testing.F) {
	valid := EncodeIndex([]Entry{
		{
			Name: "a.txt", Method: MethodStore, Offset: HeaderSize, CompSize: 5, Size: 5,
			CRC32: 1, ModTime: 1,
		},
		{
			Name: "dir/b.bin", Method: MethodZstd, Offset: HeaderSize + 5, CompSize: 12, Size: 8,
			CRC32: 2, ModTime: 2, ChunkSize: 4, Chunks: []uint32{5, 7},
		},
	})
	f.Add(valid)
	f.Add([]byte{0, 0, 0, 0})
	f.Add([]byte{1, 0, 0, 0, 0, 0})
	f.Add([]byte{})
	const dataStart = int64(HeaderSize)
	const dataLimit = int64(HeaderSize) + (1 << 30)
	f.Fuzz(func(t *testing.T, data []byte) {
		idx, err := ParseIndex(data, dataStart, dataLimit)
		if err != nil {
			return
		}
		if idx.RawBytes != int64(len(data)) {
			t.Fatalf("RawBytes = %d, want %d", idx.RawBytes, len(data))
		}
		seen := make(map[string]bool, len(idx.Entries))
		for i := range idx.Entries {
			e := &idx.Entries[i]
			if !ValidName(e.Name) {
				t.Fatalf("accepted invalid entry name %q", e.Name)
			}
			if seen[e.Name] {
				t.Fatalf("accepted duplicate entry name %q", e.Name)
			}
			seen[e.Name] = true
			if i > 0 && idx.Entries[i-1].Name >= e.Name {
				t.Fatalf("entries not sorted at %d: %q >= %q", i, idx.Entries[i-1].Name, e.Name)
			}
			if e.Offset < dataStart || e.Offset > dataLimit-e.CompSize {
				t.Fatalf("accepted out-of-range offset/compSize: %+v", *e)
			}
			if e.Method == MethodZstd {
				var sum int64
				for _, c := range e.Chunks {
					sum += int64(c)
				}
				if sum != e.CompSize || len(e.Chunks) == 0 {
					t.Fatalf("zstd entry chunk sum = %d, want %d (%+v)", sum, e.CompSize, *e)
				}
			}
		}
	})
}

func FuzzNormalizeEntryName(f *testing.F) {
	for _, seed := range []string{
		"a/b.txt",
		"./a/b.txt",
		`a\b\c.txt`,
		"../escape",
		"a//b",
		"/abs/path",
		"trailing/",
		"with\x00nul",
		"",
		"日本語/ファイル.txt",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		out, ok := NormalizeEntryName(name)
		if !ok {
			return
		}
		if !ValidName(out) {
			t.Fatalf("NormalizeEntryName(%q) = %q which is not valid", name, out)
		}
		again, ok := NormalizeEntryName(out)
		if !ok || again != out {
			t.Fatalf("NormalizeEntryName not idempotent for %q: %q, %v", name, again, ok)
		}
	})
}

func FuzzChunkedReader(f *testing.F) {
	plain := []byte("chunked zstd payload 0123456789")
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		f.Fatal(err)
	}
	valid := enc.EncodeAll(plain, nil)
	f.Add(valid)
	f.Add([]byte{})
	f.Add([]byte{0x28, 0xb5, 0x2f, 0xfd})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		cr, err := NewChunkedReader(bytes.NewReader(data), []uint32{uint32(len(data))}, 64, 64, nil)
		if err != nil {
			return
		}
		defer cr.Close()
		out, err := io.ReadAll(io.LimitReader(cr, 1<<20))
		if err != nil {
			return
		}
		if len(out) != 64 {
			t.Fatalf("decoded length = %d, want 64", len(out))
		}
	})
}
