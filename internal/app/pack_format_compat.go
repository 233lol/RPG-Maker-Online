package app

import "rpgmaker-online/internal/packfmt"

// Compatibility aliases for the pack format types, constants and helpers that
// now live in internal/packfmt. Keeping these aliases lets the runtime pack
// reader/writer and tests keep their domain vocabulary while the on-disk
// format lives in its own package.
type (
	packSourceMeta    = packfmt.SourceMeta
	packEntry         = packfmt.Entry
	packPreparedEntry = packfmt.PreparedEntry
	packIndex         = packfmt.Index
	packHeader        = packfmt.Header
	packFooter        = packfmt.Footer
	packWriteOptions  = packfmt.WriteOptions
	packWriter        = packfmt.Writer
)

const (
	packFormatVersion      = packfmt.FormatVersion
	packHeaderMagic        = packfmt.HeaderMagic
	packFooterMagic        = packfmt.FooterMagic
	packHeaderSize         = packfmt.HeaderSize
	packFooterSize         = packfmt.FooterSize
	packMethodStore        = packfmt.MethodStore
	packMethodZstd         = packfmt.MethodZstd
	packFlagIndexZstd      = packfmt.FlagIndexZstd
	packMaxIndexBytes      = packfmt.MaxIndexBytes
	packMaxEntries         = packfmt.MaxEntries
	packMaxNameBytes       = packfmt.MaxNameBytes
	packMaxDictionaryBytes = packfmt.MaxDictionaryBytes
)

var (
	errPackCorrupt         = packfmt.ErrCorrupt
	errPackFormat          = packfmt.ErrFormat
	newPackWriter          = packfmt.NewWriter
	newPackWriterToFile    = packfmt.NewWriterToFile
	parsePackHeader        = packfmt.ParseHeader
	encodePackHeader       = packfmt.EncodeHeader
	parsePackFooter        = packfmt.ParseFooter
	encodePackFooter       = packfmt.EncodeFooter
	encodePackIndex        = packfmt.EncodeIndex
	parsePackIndex         = packfmt.ParseIndex
	parsePackIndexStream   = packfmt.ParseIndexStream
	normalizePackEntryName = packfmt.NormalizeEntryName
	normalizePackCompress  = packfmt.NormalizeCompress
	packZstdDecoderOptions = packfmt.ZstdDecoderOptions

	packChunkUncompressedLen = packfmt.ChunkUncompressedLen
	newPackChunkedReader     = packfmt.NewChunkedReader

	packEntryETag             = packfmt.EntryETag
	validPackName             = packfmt.ValidName
	packPrecompressedExt      = packfmt.PrecompressedExt
	packPrecompressedMagic    = packfmt.PrecompressedMagic
	packCompressionWorthwhile = packfmt.CompressionWorthwhile
	packCompressLimit         = packfmt.CompressLimit
)
