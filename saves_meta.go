package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// SaveMetaView is a save file with human-friendly metadata extracted from the
// game's own save/global files. Extraction is best-effort: unknown or plugin
// formats simply return the raw file information without extra fields.
type SaveMetaView struct {
	SaveMeta
	SaveSummary
}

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

type globalSaveEntry struct {
	Title     string `json:"title"`
	Playtime  string `json:"playtime"`
	Timestamp int64  `json:"timestamp"`
}

type actorInfo struct {
	Name        string `json:"name"`
	CharacterNm string `json:"characterName"`
	FaceName    string `json:"faceName"`
}

type gameData struct {
	engine string
	actors []actorInfo
	maps   map[int]string
	global []*globalSaveEntry
}

func (a *App) newGameData(g Game) *gameData {
	gd := &gameData{engine: g.Engine, maps: map[int]string{}}
	var gfs gameFS
	var webRel string
	if normalizeStorageKind(g.StorageKind) != storageKindLocal() {
		var err error
		gfs, err = a.gameStorageFor(g)
		if err != nil {
			return gd
		}
		webRel = gameWebPrefix(g)
	} else {
		gfs = newLocalGameFS(g.WebRoot, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	readGameJSON := func(name string, v any) {
		b, err := gfs.ReadFile(ctx, joinGameRel(webRel, "data", name), 8<<20)
		if err != nil {
			return
		}
		_ = json.Unmarshal(trimBOM(b), v)
	}
	readGameJSON("Actors.json", &gd.actors)
	// MapInfos.json is normally an array indexed by map id; some tools emit an object.
	var mapsArr []*struct {
		Name string `json:"name"`
	}
	if b, err := gfs.ReadFile(ctx, joinGameRel(webRel, "data", "MapInfos.json"), 8<<20); err == nil {
		b = trimBOM(b)
		if json.Unmarshal(b, &mapsArr) == nil {
			for i, m := range mapsArr {
				if m != nil && m.Name != "" {
					gd.maps[i] = m.Name
				}
			}
		} else {
			var mapsObj map[string]*struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(b, &mapsObj) == nil {
				for k, m := range mapsObj {
					if id, err := strconv.Atoi(k); err == nil && m != nil && m.Name != "" {
						gd.maps[id] = m.Name
					}
				}
			}
		}
	}
	return gd
}

type gameDataCacheKey struct {
	id        int64
	updatedAt int64
	engine    string
	webRoot   string
	storageID string
}

// gameDataFor returns cached static game metadata (Actors/MapInfos) keyed by
// the game's updated_at timestamp so detail/lists do not re-read disk each time.
// The returned struct is a shallow copy; callers may replace gd.global safely.
func (a *App) gameDataFor(g Game) *gameData {
	key := gameDataCacheKey{id: g.ID, updatedAt: g.UpdatedAt, engine: g.Engine, webRoot: g.WebRoot, storageID: gameStorageIdentity(g)}
	a.gameDataMu.RLock()
	base, ok := a.gameDataCache[key]
	a.gameDataMu.RUnlock()
	if !ok {
		base = a.newGameData(g)
		a.gameDataMu.Lock()
		if len(a.gameDataCache) >= 256 {
			a.gameDataCache = map[gameDataCacheKey]*gameData{}
		}
		a.gameDataCache[key] = base
		a.gameDataMu.Unlock()
	}
	return &gameData{engine: base.engine, actors: base.actors, maps: base.maps}
}

var fileSaveRe = regexp.MustCompile(`^file(\d+)$`)

func classifySaveName(name string) (kind string, slot *int, backup bool) {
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
func lzDecompressBase64(input string) (string, error) {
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
func inflateMZSave(data []byte) ([]byte, error) {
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
func decodeSaveJSON(engine string, data []byte) ([]byte, error) {
	switch engine {
	case "mv":
		s := strings.TrimSpace(string(data))
		s = strings.TrimPrefix(s, "\ufeff")
		if s == "" {
			return nil, errors.New("empty MV save")
		}
		text, err := lzDecompressBase64(s)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return nil, errors.New("empty MV save payload")
		}
		return []byte(text), nil
	case "mz":
		return inflateMZSave(data)
	default:
		return nil, fmt.Errorf("unknown engine %q", engine)
	}
}

// ---------- save summarization ----------

func formatPlaytime(frames int64) string {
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
func extractJSONArray(raw json.RawMessage) []json.RawMessage {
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
func extractDynamicActorNames(saveJSON []byte) map[int]string {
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
		arr := extractJSONArray(raw)
		if arr == nil {
			// Normal JsonEx object form: {"@":"Game_Actors","_data":[...]}.
			var obj struct {
				Data json.RawMessage `json:"_data"`
			}
			if json.Unmarshal(raw, &obj) != nil {
				return
			}
			arr = extractJSONArray(obj.Data)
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

func unparsedSaveKind(kind string) bool {
	return kind == "slot" || kind == "autosave"
}

// summarizeSaveJSON extracts playtime, party actor names and map display name
// from a decoded MV/MZ save document. It tolerates missing/plugin fields.
func summarizeSaveJSON(raw []byte, gd *gameData) (SaveSummary, bool) {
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
	runtimeNames := extractDynamicActorNames(raw)
	sum := SaveSummary{}
	if doc.System.FramesOnSave != nil {
		sum.Playtime = formatPlaytime(int64(*doc.System.FramesOnSave))
	}
	seen := map[string]bool{}
	for _, item := range extractJSONArray(doc.Party.Actors) {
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
		if name == "" && id < len(gd.actors) {
			name = strings.TrimSpace(gd.actors[id].Name)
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
		sum.Location = gd.maps[doc.Map.MapID]
	}
	return sum, true
}

// enrichSaveMetas decorates save metadata with slot/summary information.
func (a *App) enrichSaveMetas(userID int64, g Game, metas []SaveMeta) []SaveMetaView {
	gd := a.gameDataFor(g)

	type summaryPlan struct {
		cacheKey string
		cached   SaveSummary
		hit      bool
		data     []byte
	}
	plans := make(map[int64]*summaryPlan, len(metas))
	needData := make([]int64, 0, len(metas))
	seenNeed := map[int64]bool{}
	addNeed := func(id int64) {
		if !seenNeed[id] {
			seenNeed[id] = true
			needData = append(needData, id)
		}
	}
	var globalID int64
	for _, m := range metas {
		if m.Deleted {
			continue
		}
		cacheKey := fmt.Sprintf("%d:%d:%s:%s:%s", g.ID, g.UpdatedAt, g.Engine, gameStorageIdentity(g), m.SHA256)
		plan := &summaryPlan{cacheKey: cacheKey}
		plans[m.ID] = plan
		if cached, ok := a.getCachedSummary(cacheKey); ok {
			plan.cached, plan.hit = cached, true
		} else {
			addNeed(m.ID)
		}
		kind, _, _ := classifySaveName(m.Name)
		if kind == "global" && globalID == 0 {
			globalID = m.ID
			addNeed(m.ID)
		}
	}

	if len(needData) > 0 {
		if dataByID, err := a.store.SaveFileDataByIDs(userID, g.ID, needData); err == nil {
			for id, data := range dataByID {
				if plan := plans[id]; plan != nil {
					plan.data = data
				}
			}
		}
	}
	if globalID != 0 {
		if plan := plans[globalID]; plan != nil && len(plan.data) > 0 {
			if raw, err := decodeSaveJSON(g.Engine, plan.data); err == nil {
				_ = json.Unmarshal(raw, &gd.global)
			}
		}
	}

	out := make([]SaveMetaView, 0, len(metas))
	for _, m := range metas {
		view := SaveMetaView{SaveMeta: m}
		kind, slot, backup := classifySaveName(m.Name)
		view.Kind, view.Slot, view.Backup = kind, slot, backup

		if m.Deleted {
			view.Timestamp = m.UpdatedAt
			out = append(out, view)
			continue
		}
		var parsed SaveSummary
		haveParsed := false
		if plan := plans[m.ID]; plan != nil {
			if plan.hit {
				parsed, haveParsed = plan.cached, true
			} else if len(plan.data) > 0 {
				if raw, err := decodeSaveJSON(g.Engine, plan.data); err == nil {
					if sum, ok := summarizeSaveJSON(raw, gd); ok {
						parsed, haveParsed = sum, true
						plan.cached, plan.hit = sum, true
						a.putCachedSummary(plan.cacheKey, sum)
					} else if unparsedSaveKind(kind) {
						parsed, haveParsed = SaveSummary{Unparsed: true}, true
						plan.cached, plan.hit = parsed, true
						a.putCachedSummary(plan.cacheKey, parsed)
					}
				} else if unparsedSaveKind(kind) {
					parsed, haveParsed = SaveSummary{Unparsed: true}, true
					plan.cached, plan.hit = parsed, true
					a.putCachedSummary(plan.cacheKey, parsed)
				}
			}
		}
		if haveParsed {
			view.Playtime = parsed.Playtime
			view.Characters = parsed.Characters
			view.Location = parsed.Location
			view.Unparsed = parsed.Unparsed
		}
		if kind == "slot" && slot != nil && *slot >= 0 && *slot < len(gd.global) && gd.global[*slot] != nil {
			ge := gd.global[*slot]
			if view.Playtime == "" {
				view.Playtime = ge.Playtime
			}
			if ge.Timestamp > 0 {
				view.Timestamp = ge.Timestamp / 1000
			}
		}
		if view.Timestamp == 0 {
			view.Timestamp = m.UpdatedAt
		}
		out = append(out, view)
	}
	return out
}
