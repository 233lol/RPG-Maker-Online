package savemeta

import (
	"bytes"
	"strings"
	"testing"
)

func TestEncodeSaveJSONRoundTripMV(t *testing.T) {
	for _, text := range []string{
		`{"system":{"_framesOnSave":120},"party":{"_gold":500},"actors":{}}`,
		`{"text":"你好 RPG Maker ★ émoji 🎮","nested":{"a":[1,2,3]}}`,
		strings.Repeat("abc123", 300),
	} {
		encoded := LZCompressBase64(text)
		decoded, err := LZDecompressBase64(encoded)
		if err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if decoded != text {
			t.Fatalf("round trip mismatch:\n got %q\nwant %q", decoded, text)
		}
		payload, err := EncodeSaveJSON("mv", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := DecodeSaveJSON("mv", payload)
		if err != nil || string(raw) != text {
			t.Fatalf("DecodeSaveJSON round trip = %q, %v", raw, err)
		}
	}
}

func TestEncodeSaveJSONRoundTripMZ(t *testing.T) {
	text := `{"system":{"_framesOnSave":60},"party":{"_gold":42},"note":"你好"}`
	payload, err := EncodeSaveJSON("mz", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := DecodeSaveJSON("mz", payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, []byte(text)) {
		t.Fatalf("MZ round trip = %q", raw)
	}
	if _, err := EncodeSaveJSON("unknown", nil); err == nil {
		t.Fatal("expected error for unknown engine")
	}
}
