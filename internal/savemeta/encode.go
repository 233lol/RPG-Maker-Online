package savemeta

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

// LZCompressBase64 encodes text as LZString.compressToBase64 output, matching
// the format expected by MV's local-file saves.
func LZCompressBase64(input string) string {
	units := utf16.Encode([]rune(input))
	keyOf := func(u []uint16) string {
		buf := make([]byte, len(u)*2)
		for i, v := range u {
			binary.BigEndian.PutUint16(buf[i*2:], v)
		}
		return string(buf)
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	const bitsPerChar = 6
	dictionary := map[string]int{}
	toCreate := map[string]bool{}
	dictSize := 3
	numBits := uint32(2)
	enlargeIn := 2
	data := make([]byte, 0, len(input))
	var dataVal uint32
	dataPos := 0
	writeBit := func(bit uint32) {
		dataVal = (dataVal << 1) | (bit & 1)
		if dataPos == bitsPerChar-1 {
			data = append(data, alphabet[dataVal])
			dataVal = 0
			dataPos = 0
		} else {
			dataPos++
		}
	}
	writeValue := func(value int) {
		for i := uint32(0); i < numBits; i++ {
			writeBit(uint32(value) >> i)
		}
	}
	writeChar := func(c uint16) {
		if c < 256 {
			for i := uint32(0); i < numBits; i++ {
				writeBit(0)
			}
			value := uint32(c)
			for i := 0; i < 8; i++ {
				writeBit(value & 1)
				value >>= 1
			}
		} else {
			for i := uint32(0); i < numBits; i++ {
				if i == 0 {
					writeBit(1)
				} else {
					writeBit(0)
				}
			}
			value := uint32(c)
			for i := 0; i < 16; i++ {
				writeBit(value & 1)
				value >>= 1
			}
		}
	}
	decrementEnlarge := func() {
		enlargeIn--
		if enlargeIn == 0 {
			enlargeIn = 1 << numBits
			numBits++
		}
	}

	var w []uint16
	for _, c := range units {
		charKey := keyOf([]uint16{c})
		if _, ok := dictionary[charKey]; !ok {
			dictionary[charKey] = dictSize
			dictSize++
			toCreate[charKey] = true
		}
		wc := make([]uint16, len(w)+1)
		copy(wc, w)
		wc[len(w)] = c
		wcKey := keyOf(wc)
		if _, ok := dictionary[wcKey]; ok {
			w = wc
			continue
		}
		wKey := keyOf(w)
		if toCreate[wKey] {
			writeChar(w[0])
			decrementEnlarge()
			delete(toCreate, wKey)
		} else {
			writeValue(dictionary[wKey])
		}
		decrementEnlarge()
		dictionary[wcKey] = dictSize
		dictSize++
		w = []uint16{c}
	}
	if len(w) > 0 {
		wKey := keyOf(w)
		if toCreate[wKey] {
			writeChar(w[0])
			decrementEnlarge()
			delete(toCreate, wKey)
		} else {
			writeValue(dictionary[wKey])
		}
		decrementEnlarge()
	}
	// End-of-stream marker (value 2).
	writeValue(2)
	// Flush pending bits padded with zeros until one full character is emitted.
	for {
		dataVal <<= 1
		if dataPos == bitsPerChar-1 {
			data = append(data, alphabet[dataVal])
			break
		}
		dataPos++
	}
	return string(data)
}

// EncodeSaveJSON converts decoded JsonEx JSON text back into an MV or MZ save
// payload suitable for storing as save file content.
func EncodeSaveJSON(engine string, raw []byte) ([]byte, error) {
	switch engine {
	case "mv":
		return []byte(LZCompressBase64(string(raw))), nil
	case "mz":
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		if _, err := zw.Write(raw); err != nil {
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		// MZ stores the zlib bytes as a UTF-8-encoded binary JS string.
		var b strings.Builder
		for _, c := range buf.Bytes() {
			b.WriteRune(rune(c))
		}
		return []byte(b.String()), nil
	default:
		return nil, errors.New("unknown engine")
	}
}
