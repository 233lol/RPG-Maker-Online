package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"rpgmaker-online/internal/savemeta"
)

// SaveMetaView is a save file with human-friendly metadata extracted from the
// game's own save/global files. Extraction is best-effort: unknown or plugin
// formats simply return the raw file information without extra fields.
type SaveMetaView struct {
	SaveMeta
	SaveSummary
}

type (
	SaveSummary     = savemeta.SaveSummary
	actorInfo       = savemeta.ActorInfo
	globalSaveEntry = savemeta.GlobalSaveEntry
	gameData        = savemeta.GameData
)

var (
	classifySaveName         = savemeta.ClassifySaveName
	lzDecompressBase64       = savemeta.LZDecompressBase64
	inflateMZSave            = savemeta.InflateMZSave
	decodeSaveJSON           = savemeta.DecodeSaveJSON
	formatPlaytime           = savemeta.FormatPlaytime
	extractJSONArray         = savemeta.ExtractJSONArray
	extractDynamicActorNames = savemeta.ExtractDynamicActorNames
	unparsedSaveKind         = savemeta.UnparsedSaveKind
	summarizeSaveJSON        = savemeta.SummarizeSaveJSON
)

func (a *App) newGameData(g Game) *gameData {
	gd := &gameData{Engine: g.Engine, Maps: map[int]string{}}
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
	readGameJSON("Actors.json", &gd.Actors)
	// MapInfos.json is normally an array indexed by map id; some tools emit an object.
	var mapsArr []*struct {
		Name string `json:"name"`
	}
	if b, err := gfs.ReadFile(ctx, joinGameRel(webRel, "data", "MapInfos.json"), 8<<20); err == nil {
		b = trimBOM(b)
		if json.Unmarshal(b, &mapsArr) == nil {
			for i, m := range mapsArr {
				if m != nil && m.Name != "" {
					gd.Maps[i] = m.Name
				}
			}
		} else {
			var mapsObj map[string]*struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(b, &mapsObj) == nil {
				for k, m := range mapsObj {
					if id, err := strconv.Atoi(k); err == nil && m != nil && m.Name != "" {
						gd.Maps[id] = m.Name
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
// The returned struct is a shallow copy; callers may replace gd.Global safely.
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
	return &gameData{Engine: base.Engine, Actors: base.Actors, Maps: base.Maps}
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
				_ = json.Unmarshal(raw, &gd.Global)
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
		if kind == "slot" && slot != nil && *slot >= 0 && *slot < len(gd.Global) && gd.Global[*slot] != nil {
			ge := gd.Global[*slot]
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
