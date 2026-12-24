package savemeta

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeSaveJSONErrorsAndFormats(t *testing.T) {
	if _, err := DecodeSaveJSON("mv", []byte(" \n\t")); err == nil {
		t.Fatal("empty MV save should fail")
	}
	if got, err := DecodeSaveJSON("mv", []byte("\ufeff"+testMVHello)); err != nil || string(got) != "hello world" {
		t.Fatalf("BOM MV save = %q, %v", got, err)
	}
	// Base64 input without trailing padding still decodes via the padding fallback.
	if got, err := LZDecompressBase64(strings.TrimRight(testMVHello, "=")); err != nil || got != "hello world" {
		t.Fatalf("unpadded MV save = %q, %v", got, err)
	}
	if _, err := DecodeSaveJSON("mv", []byte("!!!!")); err == nil {
		t.Fatal("invalid MV payload should fail")
	}
	if _, err := DecodeSaveJSON("mz", nil); err == nil {
		t.Fatal("empty MZ save should fail")
	}
	if _, err := DecodeSaveJSON("mz", []byte("Ā")); err == nil {
		t.Fatal("non-latin1 MZ binary string should fail")
	}
	if _, err := DecodeSaveJSON("mz", []byte("not zlib")); err == nil {
		t.Fatal("invalid MZ zlib stream should fail")
	}
	// A valid zlib header followed by truncated payload fails during inflate.
	full := encodeMZForTest(t, "{\"system\":{\"_framesOnSave\":60}}")
	if _, err := DecodeSaveJSON("mz", full[:len(full)-2]); err == nil {
		t.Fatal("truncated MZ zlib stream should fail")
	}
	if _, err := DecodeSaveJSON("vxace", []byte("{}")); err == nil {
		t.Fatal("unknown engine should fail")
	}
}

func TestFormatPlaytimeAndUnparsedKinds(t *testing.T) {
	cases := []struct {
		frames int64
		want   string
	}{
		{-60, "00:00:00"},
		{0, "00:00:00"},
		{59, "00:00:00"},
		{60, "00:00:01"},
		{60 * 61, "00:01:01"},
		{60 * 60 * 60 * 25, "25:00:00"},
	}
	for _, tc := range cases {
		if got := FormatPlaytime(tc.frames); got != tc.want {
			t.Errorf("FormatPlaytime(%d) = %q, want %q", tc.frames, got, tc.want)
		}
	}
	for _, kind := range []string{"slot", "autosave"} {
		if !UnparsedSaveKind(kind) {
			t.Errorf("UnparsedSaveKind(%q) = false", kind)
		}
	}
	for _, kind := range []string{"", "config", "global", "other"} {
		if UnparsedSaveKind(kind) {
			t.Errorf("UnparsedSaveKind(%q) = true", kind)
		}
	}
}

func TestExtractJSONArrayVariants(t *testing.T) {
	if got := ExtractJSONArray(nil); got != nil {
		t.Fatalf("nil array = %v", got)
	}
	arr := ExtractJSONArray(json.RawMessage(`[1,2,3]`))
	if len(arr) != 3 || string(arr[1]) != "2" {
		t.Fatalf("plain array = %v", arr)
	}
	wrapped := ExtractJSONArray(json.RawMessage(`{"@c":1,"@a":[{"id":1},"x"]}`))
	if len(wrapped) != 2 || string(wrapped[0]) != `{"id":1}` {
		t.Fatalf("wrapped array = %v", wrapped)
	}
	if got := ExtractJSONArray(json.RawMessage(`{"@a":`)); got != nil {
		t.Fatalf("malformed array = %v", got)
	}
	if got := ExtractJSONArray(json.RawMessage(`"scalar"`)); got != nil {
		t.Fatalf("scalar array = %v", got)
	}
}

func TestExtractDynamicActorNamesEdgeCases(t *testing.T) {
	if got := ExtractDynamicActorNames([]byte("not json")); got != nil {
		t.Fatalf("invalid document names = %v", got)
	}
	if got := ExtractDynamicActorNames([]byte(`{"actors":null,"gameActors":{"_data":[]}}`)); got != nil {
		t.Fatalf("empty names = %v", got)
	}
	raw := []byte(`{
		"actors":[null,{"_name":"Alice"},null,{"_name":"  Bob  "},{"_name":""},null,{"_name":123}],
		"gameActors":{"_data":[null,{"_name":"Override"},{"_name":"Ignored"}]}
	}`)
	got := ExtractDynamicActorNames(raw)
	if len(got) != 3 || got[1] != "Override" || got[2] != "Ignored" || got[3] != "Bob" {
		t.Fatalf("dynamic names = %v", got)
	}
	// Invalid _data and oddly shaped actor entries must be ignored without panicking.
	got = ExtractDynamicActorNames([]byte(`{"actors":{"_data":"bad"}}`))
	if got != nil {
		t.Fatalf("bad actors data names = %v", got)
	}
	if got := ExtractDynamicActorNames([]byte(`{"actors":"scalar"}`)); got != nil {
		t.Fatalf("scalar actors names = %v", got)
	}
}

func TestSummarizeSaveJSONEdgeCases(t *testing.T) {
	gd := &GameData{
		Engine: "mv",
		Actors: []ActorInfo{{}, {Name: "  Alice  "}, {Name: "Bob"}, {Name: "Alice"}},
		Maps:   map[int]string{7: "Cave"},
	}

	if _, ok := SummarizeSaveJSON([]byte(`not json`), gd); ok {
		t.Fatal("invalid JSON should not summarize")
	}
	// Recognizable only because of map id, with frames/party omitted.
	sum, ok := SummarizeSaveJSON([]byte(`{"map":{"_mapId":7}}`), gd)
	if !ok || sum.Location != "Cave" || sum.Playtime != "" {
		t.Fatalf("map-only summary = %+v ok=%v", sum, ok)
	}
	// Map id not present in GameData yields an empty location.
	sum, ok = SummarizeSaveJSON([]byte(`{"map":{"_mapId":99}}`), gd)
	if !ok || sum.Location != "" {
		t.Fatalf("unknown map summary = %+v ok=%v", sum, ok)
	}
	if _, ok := SummarizeSaveJSON([]byte(`{}`), gd); ok {
		t.Fatal("empty document should not summarize")
	}

	// Party parsing skips invalid entries, dedupes names and caps at four.
	raw := []byte(`{
		"system":{"_framesOnSave":-5},
		"party":{"_actors":[
			"bad",{"@a":[]},"0","99999",0,99999,1,3,2,2,1,3,1
		]},
		"map":{"_mapId":7,"_displayName":"  "}
	}`)
	sum, ok = SummarizeSaveJSON(raw, gd)
	if !ok {
		t.Fatal("party summary failed")
	}
	if sum.Playtime != "00:00:00" {
		t.Errorf("negative playtime = %q", sum.Playtime)
	}
	want := []string{"Alice", "Bob"}
	if len(sum.Characters) != len(want) {
		t.Fatalf("characters = %v, want %v", sum.Characters, want)
	}
	for i := range want {
		if sum.Characters[i] != want[i] {
			t.Errorf("characters[%d] = %q, want %q", i, sum.Characters[i], want[i])
		}
	}
	if sum.Location != "Cave" {
		t.Errorf("blank display name should fall back to map id, got %q", sum.Location)
	}

	// A party with more than four distinct names is truncated to four.
	raw = []byte(`{
		"system":{"_framesOnSave":120},
		"party":{"_actors":[1,2,3,4,5,6]},
		"actors":[null,{"_name":"A"},{"_name":"B"},{"_name":"C"},{"_name":"D"},{"_name":"E"}]
	}`)
	sum, ok = SummarizeSaveJSON(raw, &GameData{Engine: "mz"})
	if !ok || len(sum.Characters) != 4 || strings.Join(sum.Characters, ",") != "A,B,C,D" {
		t.Fatalf("truncated characters = %v ok=%v", sum.Characters, ok)
	}
}
