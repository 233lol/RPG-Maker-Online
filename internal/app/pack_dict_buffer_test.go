package app

import (
	"bytes"
	"strings"
	"testing"
)

func TestReadPackDictionarySampleUsesBoundedBuffer(t *testing.T) {
	long := strings.Repeat("abcdef", packDictionaryMaxSample)
	got := readPackDictionarySample(strings.NewReader(long))
	if len(got) != packDictionaryMaxSample || string(got) != long[:packDictionaryMaxSample] {
		t.Fatalf("bounded sample len=%d", len(got))
	}
	// Returned slices own their backing storage; reusing the pool for the
	// next sample must not overwrite the previous result.
	second := readPackDictionarySample(bytes.NewReader([]byte("second")))
	if string(got) != long[:packDictionaryMaxSample] || string(second) != "second" {
		t.Fatalf("sample buffer aliasing: first len=%d second=%q", len(got), second)
	}
	if short := readPackDictionarySample(strings.NewReader("tiny")); string(short) != "tiny" {
		t.Fatalf("short sample = %q", short)
	}
}
