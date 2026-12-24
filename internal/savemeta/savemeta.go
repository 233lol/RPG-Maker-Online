package savemeta

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// SaveSummary is the best-effort human-friendly metadata extracted from a
// save document (slot kind, playtime, party characters, map name, timestamp).
type SaveSummary struct {
	Kind       string   `json:"kind"`
	Slot       *int     `json:"slot,omitempty"`
	Playtime   string   `json:"playtime,omitempty"`
	Characters []string `json:"characters,omitempty"`
	Location   string   `json:"location,omitempty"`
	Timestamp  int64    `json:"timestamp,omitempty"`
	Backup     bool     `json:"backup,omitempty"`
	Unparsed   bool     `json:"unparsed,omitempty"`
}

// ActorInfo mirrors the name fields of an Actors.json entry.
type ActorInfo struct {
	Name        string `json:"name"`
	CharacterNm string `json:"characterName"`
	FaceName    string `json:"faceName"`
}

// GlobalSaveEntry mirrors an entry of a decoded global.rpgsave file.
type GlobalSaveEntry struct {
	Title     string `json:"title"`
	Playtime  string `json:"playtime"`
	Timestamp int64  `json:"timestamp"`
}

// GameData is static per-game metadata used to enrich save summaries.
type GameData struct {
	Engine string
	Actors []ActorInfo
	Maps   map[int]string
	Global []*GlobalSaveEntry
}

var fileSaveRe = regexp.MustCompile(`^file(\d+)$`)

func ClassifySaveName(name string) (kind string, slot *int, backup bool) {
	base := name
	if strings.HasSuffix(base, ".bak") {
		backup = true
		base = strings.TrimSuffix(base, ".bak")
	} else if strings.HasSuffix(base, "_") {
		backup = true
		base = strings.TrimSuffix(base, "_")
	}
	for _, ext := range []string{".rpgsave", ".rmmzsave"} {
		if strings.HasSuffix(base, ext) {
			base = strings.TrimSuffix(base, ext)
			break
		}
	}
	if m := fileSaveRe.FindStringSubmatch(base); m != nil {
		n, _ := strconv.Atoi(m[1])
		kind = "slot"
		slot = &n
		return
	}
	switch base {
	case "autosave":
		kind = "autosave"
	case "config":
		kind = "config"
	case "global":
		kind = "global"
	default:
		kind = "other"
	}
	return
}

// ---------- save decoders ----------

// lzDecompressBase64 decodes LZString.compressToBase64 output (used by MV's
// local-file saves). It is a Go port of LZString.decompress/_decompress working
// on UTF-16 code units to preserve surrogate pairs exactly.
func LZDecompressBase64(input string) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	vals := make(map[rune]int, len(alphabet))
	for i, r := range alphabet {
		vals[r] = i
	}
	var clean []rune
	for _, r := range input {
		if _, ok := vals[r]; ok {
			clean = append(clean, r)
		}
	}
	// Base64 -> UTF-16 code units (LZString's base64 layer).
	units := make([]uint16, 0, len(clean)*3/4+4)
	var residual uint32
	get := func(i int) int {
		if i >= len(clean) {
			return 64
		}
		return vals[clean[i]]
	}
	for c, n := 0, 0; c < len(clean); c, n = c+4, n+1 {
		u, a, f, l := get(c), get(c+1), get(c+2), get(c+3)
		s := uint32((a&15)<<4 | f>>2)
		o := uint32((f&3)<<6 | l)
		i := uint32(u<<2 | a>>4)
		if n%2 == 0 {
			residual = i << 8
			if f != 64 {
				units = append(units, uint16(residual|s))
			}
			if l != 64 {
				residual = o << 8
			}
		} else {
			units = append(units, uint16(residual|i))
			if f != 64 {
				residual = s << 8
			}
			if l != 64 {
				units = append(units, uint16(residual|o))
			}
		}
	}
	if len(units) == 0 {
		return "", nil
	}
	return lzDecompressUnits(units)
}

func lzDecompressUnits(units []uint16) (string, error) {
	decode := func(length int, resetValue uint32, getNext func(int) uint16) (string, error) {
		var dictionary [][]uint16
		next := 0
		enlargeIn := uint32(4)
		dictSize := 4
		numBits := uint32(3)
		var entry []uint16
		var result []uint16
		var w []uint16

		val := getNext(0)
		position := resetValue
		index := 1

		readBits := func(n uint32) uint32 {
			var bits uint32
			var power uint32 = 1
			maxpower := uint32(1) << n
			for power != maxpower {
				resb := val & uint16(position)
				position >>= 1
				if position == 0 {
					position = resetValue
					val = getNext(index)
					index++
				}
				if resb > 0 {
					bits += power
				}
				power <<= 1
			}
			return bits
		}

		for i := 0; i < 3; i++ {
			dictionary = append(dictionary, []uint16{uint16(i)})
		}
		next = int(readBits(2))
		switch next {
		case 0:
			c := readBits(8)
			entry = []uint16{uint16(c)}
		case 1:
			c := readBits(16)
			entry = []uint16{uint16(c)}
		case 2:
			return "", nil
		default:
			return "", errors.New("invalid lzstring header")
		}
		dictionary = append(dictionary, entry)
		w = entry
		result = append(result, entry...)

		for {
			if index > length {
				return "", nil
			}
			c := int(readBits(numBits))
			switch c {
			case 0:
				dictionary = append(dictionary, []uint16{uint16(readBits(8))})
				c = dictSize
				dictSize++
				enlargeIn--
			case 1:
				dictionary = append(dictionary, []uint16{uint16(readBits(16))})
				c = dictSize
				dictSize++
				enlargeIn--
			case 2:
				return string(utf16.Decode(result)), nil
			}
			if enlargeIn == 0 {
				enlargeIn = uint32(1) << numBits
				numBits++
			}
			var entry []uint16
			if c < len(dictionary) {
				entry = dictionary[c]
				if len(entry) == 0 {
					return "", errors.New("invalid lzstring data")
				}
			} else if c == dictSize {
				if len(w) == 0 {
					return "", errors.New("invalid lzstring data")
				}
				entry = append(append([]uint16{}, w...), w[0])
			} else {
				return "", errors.New("invalid lzstring data")
			}
			if len(entry) == 0 {
				return "", errors.New("invalid lzstring data")
			}
			result = append(result, entry...)
			dictionary = append(dictionary, append(append([]uint16{}, w...), entry[0]))
			dictSize++
			enlargeIn--
			w = entry
			if enlargeIn == 0 {
				enlargeIn = uint32(1) << numBits
				numBits++
			}
		}
	}

	// getNextValue for UTF-16 strings: JS charCodeAt(index) (0 when out of range).
	nextUnit := func(i int) uint16 {
		if i >= 0 && i < len(units) {
			return units[i]
		}
		return 0
	}
	return decode(len(units), 32768, nextUnit)
}

// inflateMZSave decodes MZ's "<zlib bytes stored as a binary JS string>"
// representation. The DB holds the UTF-8 bytes of that binary string.
func InflateMZSave(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty MZ save")
	}
	raw := make([]byte, 0, len(data))
	for _, r := range string(data) {
		if r > 0xff {
			return nil, errors.New("invalid MZ binary string")
		}
		raw = append(raw, byte(r))
	}
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, 128<<20))
	if err != nil {
		return nil, err
	}
	return out, nil
}

// decodeSaveJSON returns the JsonEx JSON text of an MV or MZ save/config file.
func DecodeSaveJSON(engine string, data []byte) ([]byte, error) {
	switch engine {
	case "mv":
		s := strings.TrimSpace(string(data))
		s = strings.TrimPrefix(s, "\ufeff")
		if s == "" {
			return nil, errors.New("empty MV save")
		}
		text, err := LZDecompressBase64(s)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return nil, errors.New("empty MV save payload")
		}
		return []byte(text), nil
	case "mz":
		return InflateMZSave(data)
	default:
		return nil, fmt.Errorf("unknown engine %q", engine)
	}
}

// ---------- save summarization ----------

func FormatPlaytime(frames int64) string {
	if frames < 0 {
		frames = 0
	}
	sec := frames / 60
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

// extractJSONArray decodes a JsonEx array, which is normally a plain JSON
// array but can be wrapped as {"@c": id, "@a": [...]} in older MV saves.
func ExtractJSONArray(raw json.RawMessage) []json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		return arr
	}
	var obj struct {
		A []json.RawMessage `json:"@a"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.A
	}
	return nil
}

// extractDynamicActorNames reads Game_Actors from a decoded save document.
// Plugins and events may rename actors at runtime; those names live in
// "_name" on each serialized Game_Actor entry and override Actors.json for
// display. Missing/older/malformed structures simply yield no names.
func ExtractDynamicActorNames(saveJSON []byte) map[int]string {
	var doc struct {
		Actors     json.RawMessage `json:"actors"`
		GameActors json.RawMessage `json:"gameActors"`
	}
	if json.Unmarshal(saveJSON, &doc) != nil {
		return nil
	}
	var names map[int]string
	collect := func(raw json.RawMessage) {
		if len(raw) == 0 {
			return
		}
		arr := ExtractJSONArray(raw)
		if arr == nil {
			// Normal JsonEx object form: {"@":"Game_Actors","_data":[...]}.
			var obj struct {
				Data json.RawMessage `json:"_data"`
			}
			if json.Unmarshal(raw, &obj) != nil {
				return
			}
			arr = ExtractJSONArray(obj.Data)
		}
		for i, item := range arr {
			if i == 0 || i > 9999 || len(item) == 0 || string(item) == "null" {
				continue
			}
			var actor struct {
				Name string `json:"_name"`
			}
			if json.Unmarshal(item, &actor) != nil {
				continue
			}
			name := strings.TrimSpace(actor.Name)
			if name == "" {
				continue
			}
			if names == nil {
				names = map[int]string{}
			}
			names[i] = name
		}
	}
	collect(doc.Actors)
	collect(doc.GameActors)
	return names
}

func UnparsedSaveKind(kind string) bool {
	return kind == "slot" || kind == "autosave"
}

// summarizeSaveJSON extracts playtime, party actor names and map display name
// from a decoded MV/MZ save document. It tolerates missing/plugin fields.
func SummarizeSaveJSON(raw []byte, gd *GameData) (SaveSummary, bool) {
	var doc struct {
		System struct {
			FramesOnSave *float64 `json:"_framesOnSave"`
		} `json:"system"`
		Party struct {
			Actors json.RawMessage `json:"_actors"`
		} `json:"party"`
		Map struct {
			MapID       int    `json:"_mapId"`
			DisplayName string `json:"_displayName"`
		} `json:"map"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return SaveSummary{}, false
	}
	if doc.System.FramesOnSave == nil && doc.Party.Actors == nil && doc.Map.MapID == 0 {
		// Not a recognizable RPG Maker save document (e.g. a test/custom file).
		return SaveSummary{}, false
	}
	runtimeNames := ExtractDynamicActorNames(raw)
	sum := SaveSummary{}
	if doc.System.FramesOnSave != nil {
		sum.Playtime = FormatPlaytime(int64(*doc.System.FramesOnSave))
	}
	seen := map[string]bool{}
	for _, item := range ExtractJSONArray(doc.Party.Actors) {
		var id int
		if json.Unmarshal(item, &id) != nil {
			var ref struct {
				A []int `json:"@a"`
			}
			if json.Unmarshal(item, &ref) != nil || len(ref.A) == 0 {
				continue
			}
			id = ref.A[0]
		}
		if id <= 0 || id > 9999 {
			continue
		}
		name := runtimeNames[id]
		if name == "" && id < len(gd.Actors) {
			name = strings.TrimSpace(gd.Actors[id].Name)
		}
		if name == "" {
			// Some games assign display names dynamically via events/plugins,
			// leaving Actors.json empty; still show which party members exist.
			name = fmt.Sprintf("角色 %d", id)
		}
		if !seen[name] {
			seen[name] = true
			sum.Characters = append(sum.Characters, name)
			if len(sum.Characters) >= 4 {
				break
			}
		}
	}
	if name := strings.TrimSpace(doc.Map.DisplayName); name != "" {
		sum.Location = name
	} else if doc.Map.MapID > 0 {
		sum.Location = gd.Maps[doc.Map.MapID]
	}
	return sum, true
}
