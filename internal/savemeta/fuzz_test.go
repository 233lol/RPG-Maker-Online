package savemeta

import (
	"bytes"
	"compress/zlib"
	"strings"
	"testing"
)

func encodeMZBinaryStringForFuzz(t testing.TB, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, b := range buf.Bytes() {
		sb.WriteRune(rune(b))
	}
	return []byte(sb.String())
}

func FuzzLZDecompressBase64(f *testing.F) {
	f.Add(testMVHello)
	f.Add(testMVUni)
	f.Add(LZCompressBase64(`{"system":{"_framesOnSave":3600},"party":{"_actors":[1,2]}}`))
	f.Add(LZCompressBase64(strings.Repeat("日本語テスト", 40)))
	f.Add("")
	f.Add("not-base64!!!")
	f.Fuzz(func(t *testing.T, input string) {
		out, err := LZDecompressBase64(input)
		if err != nil {
			return
		}
		_ = out
	})
}

func FuzzDecodeSaveJSON(f *testing.F) {
	f.Add([]byte("mv"), []byte(testMVHello))
	f.Add([]byte("mz"), encodeMZBinaryStringForFuzz(f, `{"system":{"_framesOnSave":120}}`))
	f.Add([]byte("mv"), []byte{})
	f.Add([]byte("mz"), []byte{})
	f.Add([]byte("other"), []byte("{}"))
	f.Fuzz(func(t *testing.T, engine []byte, data []byte) {
		for _, name := range []string{string(engine), "mv", "mz"} {
			_, _ = DecodeSaveJSON(name, data)
		}
	})
}

func FuzzSummarizeSaveJSON(f *testing.F) {
	gd := &GameData{
		Engine: "mz",
		Actors: []ActorInfo{{Name: "Hero"}, {Name: "Mage"}},
		Maps:   map[int]string{1: "Town", 2: "Cave"},
	}
	f.Add([]byte(`{"system":{"_framesOnSave":3600},"party":{"_actors":[1,2,{"@a":[3]}]},"map":{"_mapId":1,"_displayName":"Town"},"actors":{"@":"Game_Actors","_data":[null,{"_name":"Hero"}]}}`))
	f.Add([]byte(`{"system":{"_framesOnSave":-10},"party":{"_actors":{"@c":1,"@a":[1,2,3,4,5]}},"map":{"_mapId":999}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		sum, ok := SummarizeSaveJSON(raw, gd)
		if !ok {
			return
		}
		if len(sum.Characters) > 4 {
			t.Fatalf("too many characters: %v", sum.Characters)
		}
		_, _ = FormatPlaytime(int64(len(raw))), ExtractDynamicActorNames(raw)
	})
}
