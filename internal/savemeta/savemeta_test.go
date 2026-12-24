package savemeta

import (
	"bytes"
	"compress/zlib"
	"strings"
	"testing"
)

const (
	testMVHello = "BYUwNmD2AEDukCcwBMgAAA=="
	testMVUni   = "EoBQ4gBAsghg1gUwE4UED6g0OUDKuFA8G4Ov2gAA"
)

func encodeMZForTest(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	// MZ stores the deflate stream as a binary JS string, which the browser
	// virtual fs writes as UTF-8.
	var sb strings.Builder
	for _, b := range buf.Bytes() {
		sb.WriteRune(rune(b))
	}
	return []byte(sb.String())
}

func TestLZStringDecompressCompatibility(t *testing.T) {
	cases := map[string]string{
		testMVHello: "hello world",
		testMVUni:   "RPG Maker 异世界 🎮",
	}
	for in, want := range cases {
		got, err := LZDecompressBase64(in)
		if err != nil {
			t.Fatalf("decompress %q: %v", in, err)
		}
		if got != want {
			t.Errorf("decompress = %q, want %q", got, want)
		}
	}
}

func TestLZStringMalformedInputDoesNotPanic(t *testing.T) {
	inputs := []string{
		"zip-eight",
		"!!!!",
		"AAAA",
		"////",
		"zzzzzzzzzzzzzzzzzzzzzzzz",
	}
	for _, in := range inputs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("LZDecompressBase64(%q) panicked: %v", in, r)
				}
			}()
			_, _ = LZDecompressBase64(in)
			_, _ = DecodeSaveJSON("mv", []byte(in))
		}()
	}
}

func TestDecodeAndSummarizeMZSave(t *testing.T) {
	jsonText := `{"system":{"_framesOnSave":7200},"party":{"_actors":[1,2]},"map":{"_mapId":2}}`
	raw, err := DecodeSaveJSON("mz", encodeMZForTest(t, jsonText))
	if err != nil {
		t.Fatalf("decode mz: %v", err)
	}
	gd := &GameData{
		Engine: "mz",
		Actors: []ActorInfo{{}, {Name: "Rex"}, {Name: "Mina"}},
		Maps:   map[int]string{2: "Forest"},
	}
	sum, ok := SummarizeSaveJSON(raw, gd)
	if !ok {
		t.Fatal("summarize failed")
	}
	if sum.Playtime != "00:02:00" || sum.Location != "Forest" || len(sum.Characters) != 2 || sum.Characters[0] != "Rex" || sum.Characters[1] != "Mina" {
		t.Fatalf("unexpected MZ summary: %+v", sum)
	}
}

func TestSummarizeSaveDynamicActorNames(t *testing.T) {
	gd := &GameData{
		Engine: "mz",
		Actors: []ActorInfo{{}, {Name: "Static Hero"}, {Name: "Mina"}},
		Maps:   map[int]string{3: "Castle"},
	}
	raw := []byte(`{
		"system":{"_framesOnSave":120},
		"party":{"_actors":[1,2,3]},
		"actors":{"@":"Game_Actors","_data":[null,{"@":"Game_Actor","_name":"Renamed Hero"},{"@":"Game_Actor","_name":"  "},null]},
		"map":{"_mapId":3,"_displayName":"  Castle Interior  "}
	}`)
	sum, ok := SummarizeSaveJSON(raw, gd)
	if !ok {
		t.Fatal("summarize failed")
	}
	want := []string{"Renamed Hero", "Mina", "角色 3"}
	if len(sum.Characters) != len(want) {
		t.Fatalf("characters = %v, want %v", sum.Characters, want)
	}
	for i := range want {
		if sum.Characters[i] != want[i] {
			t.Errorf("characters[%d] = %q, want %q", i, sum.Characters[i], want[i])
		}
	}
	if sum.Location != "Castle Interior" || sum.Playtime != "00:00:02" {
		t.Errorf("unexpected summary: %+v", sum)
	}
	// Fall back to MapInfos when the save has no dynamic display name.
	fallback, ok := SummarizeSaveJSON([]byte(`{"system":{"_framesOnSave":0},"party":{"_actors":[]},"map":{"_mapId":3}}`), gd)
	if !ok || fallback.Location != "Castle" {
		t.Errorf("map fallback location = %q ok=%v", fallback.Location, ok)
	}

	// Older JsonEx wrappers and a missing Actors.json entry still resolve names.
	raw2 := []byte(`{
		"system":{"_framesOnSave":60},
		"party":{"_actors":[{"@a":[2]}]},
		"gameActors":{"@a":[null,{"_name":"Wrapped Hero"},{"_name":"From Array"}]}
	}`)
	sum2, ok := SummarizeSaveJSON(raw2, &GameData{Engine: "mv"})
	if !ok || len(sum2.Characters) != 1 || sum2.Characters[0] != "From Array" {
		t.Fatalf("wrapped actor names not parsed: %+v ok=%v", sum2, ok)
	}
}

func TestClassifySaveNames(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		slot    int
		hasSlot bool
		backup  bool
	}{
		{"file1.rpgsave", "slot", 1, true, false},
		{"file12.rmmzsave", "slot", 12, true, false},
		{"file1.rpgsave.bak", "slot", 1, true, true},
		{"file1.rmmzsave_", "slot", 1, true, true},
		{"autosave.rmmzsave", "autosave", 0, false, false},
		{"config.rpgsave", "config", 0, false, false},
		{"global.rmmzsave", "global", 0, false, false},
		{"common.rpgsave", "other", 0, false, false},
		{"achievements.rpgsave", "other", 0, false, false},
	}
	for _, c := range cases {
		kind, slot, backup := ClassifySaveName(c.name)
		if kind != c.kind || backup != c.backup || (slot != nil) != c.hasSlot || (slot != nil && *slot != c.slot) {
			t.Errorf("classify(%q) = (%s, %v, %v), want (%s, %d, %v)", c.name, kind, slot, backup, c.kind, c.slot, c.backup)
		}
	}
}
