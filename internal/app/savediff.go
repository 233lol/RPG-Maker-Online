package app

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
)

// SaveDiffEntry describes how one save file differs between two points in time.
type SaveDiffEntry struct {
	Name     string       `json:"name"`
	Status   string       `json:"status"` // added | removed | changed | unchanged
	Kind     string       `json:"kind,omitempty"`
	Slot     *int         `json:"slot,omitempty"`
	Backup   bool         `json:"backup,omitempty"`
	SizeFrom int64        `json:"size_from"`
	SizeTo   int64        `json:"size_to"`
	SHAFrom  string       `json:"sha_from,omitempty"`
	SHATo    string       `json:"sha_to,omitempty"`
	From     *SaveSummary `json:"from,omitempty"`
	To       *SaveSummary `json:"to,omitempty"`
}

type SaveDiffStats struct {
	Added     int `json:"added"`
	Removed   int `json:"removed"`
	Changed   int `json:"changed"`
	Unchanged int `json:"unchanged"`
}

type saveVersionSide struct {
	Name    string
	Size    int64
	SHA256  string
	Data    []byte
	HasData bool
	Summary *SaveSummary
}

func saveSummaryCacheKey(g Game, sha string) string {
	return "diff:" + strconv.FormatInt(g.ID, 10) + ":" + strconv.FormatInt(g.UpdatedAt, 10) + ":" + g.Engine + ":" + sha
}

func (a *App) summarizeVersion(g Game, side saveVersionSide) *SaveSummary {
	if !side.HasData || len(side.Data) == 0 {
		return nil
	}
	gd := a.gameDataFor(g)
	cacheKey := saveSummaryCacheKey(g, side.SHA256)
	if cached, ok := a.getCachedSummary(cacheKey); ok && cached.Kind != "" {
		return &cached
	}
	raw, err := decodeSaveJSON(g.Engine, side.Data)
	kind, slot, backup := classifySaveName(side.Name)
	cacheUnparsed := func() *SaveSummary {
		sum := SaveSummary{Kind: kind, Slot: slot, Backup: backup, Unparsed: true}
		a.putCachedSummary(cacheKey, sum)
		return &sum
	}
	if err != nil {
		if unparsedSaveKind(kind) {
			return cacheUnparsed()
		}
		return nil
	}
	sum, ok := summarizeSaveJSON(raw, gd)
	if !ok {
		if unparsedSaveKind(kind) {
			return cacheUnparsed()
		}
		return nil
	}
	sum.Kind, sum.Slot, sum.Backup = kind, slot, backup
	a.putCachedSummary(cacheKey, sum)
	return &sum
}

func diffSaveSets(g Game, a *App, from, to map[string]saveVersionSide) ([]SaveDiffEntry, SaveDiffStats) {
	names := map[string]bool{}
	for n := range from {
		names[n] = true
	}
	for n := range to {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)

	out := make([]SaveDiffEntry, 0, len(sorted))
	var stats SaveDiffStats
	for _, name := range sorted {
		f, hasF := from[name]
		t, hasT := to[name]
		e := SaveDiffEntry{Name: name}
		if kind, slot, backup := classifySaveName(name); true {
			e.Kind, e.Slot, e.Backup = kind, slot, backup
		}
		switch {
		case !hasF && hasT:
			e.Status = "added"
			stats.Added++
		case hasF && !hasT:
			e.Status = "removed"
			stats.Removed++
		case f.SHA256 == t.SHA256:
			e.Status = "unchanged"
			stats.Unchanged++
		default:
			e.Status = "changed"
			stats.Changed++
		}
		if hasF {
			e.SizeFrom, e.SHAFrom = f.Size, f.SHA256
			if f.Summary != nil {
				e.From = f.Summary
			} else {
				e.From = a.summarizeVersion(g, f)
			}
		}
		if hasT {
			e.SizeTo, e.SHATo = t.Size, t.SHA256
			if t.Summary != nil {
				e.To = t.Summary
			} else {
				e.To = a.summarizeVersion(g, t)
			}
		}
		out = append(out, e)
	}
	// Show meaningful changes first, unchanged files last.
	order := map[string]int{"changed": 0, "added": 1, "removed": 2, "unchanged": 3}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].Status] < order[out[j].Status] })
	return out, stats
}

func (a *App) snapshotDiff(w http.ResponseWriter, r *http.Request, u User, game Game, gameID int64) {
	fromID, ok1 := parseID(r.URL.Query().Get("from"))
	toID, ok2 := parseID(r.URL.Query().Get("to"))
	if !ok1 || !ok2 {
		writeError(w, 400, "请指定要对比的两个快照")
		return
	}
	fromSnap, err := a.store.GetSnapshotMeta(u.ID, gameID, fromID)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "快照不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	toSnap, err := a.store.GetSnapshotMeta(u.ID, gameID, toID)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "快照不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	fromFiles, err := a.store.GetSnapshotEntriesMeta(fromID)
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	toFiles, err := a.store.GetSnapshotEntriesMeta(toID)
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	// Load and summarize one file at a time so comparing large snapshots does
	// not hold every save payload in memory at once.
	summaryCache := map[string]*SaveSummary{}
	summaryFor := func(snapshotID int64, f SnapshotEntry) *SaveSummary {
		key := f.Name + "\x00" + f.SHA256
		if s, ok := summaryCache[key]; ok {
			return s
		}
		// Reuse the global summary cache without loading the snapshot blob from
		// the database. Repeated diffs of unchanged files then cost no blob I/O.
		if cached, ok := a.getCachedSummary(saveSummaryCacheKey(game, f.SHA256)); ok && cached.Kind != "" {
			cp := cached
			summaryCache[key] = &cp
			return &cp
		}
		data, err := a.store.GetSnapshotFileData(snapshotID, f.Name, f.SHA256)
		if err != nil {
			summaryCache[key] = nil
			return nil
		}
		sum := a.summarizeVersion(game, saveVersionSide{Name: f.Name, Size: f.Size, SHA256: f.SHA256, Data: data, HasData: true})
		summaryCache[key] = sum
		return sum
	}
	from := make(map[string]saveVersionSide, len(fromFiles))
	for _, f := range fromFiles {
		from[f.Name] = saveVersionSide{Name: f.Name, Size: f.Size, SHA256: f.SHA256, Summary: summaryFor(fromID, f)}
	}
	to := make(map[string]saveVersionSide, len(toFiles))
	for _, f := range toFiles {
		to[f.Name] = saveVersionSide{Name: f.Name, Size: f.Size, SHA256: f.SHA256, Summary: summaryFor(toID, f)}
	}
	entries, stats := diffSaveSets(game, a, from, to)
	writeJSON(w, 200, map[string]any{
		"from":  map[string]any{"id": fromSnap.ID, "name": fromSnap.Name, "created_at": fromSnap.CreatedAt},
		"to":    map[string]any{"id": toSnap.ID, "name": toSnap.Name, "created_at": toSnap.CreatedAt},
		"files": entries, "stats": stats,
	})
}

func (a *App) saveRevisionDiff(w http.ResponseWriter, r *http.Request, u User, game Game, gameID int64, f SaveFile) {
	fromVer, toVer, ok := a.resolveRevisionDiffVersions(f, r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if !ok {
		writeError(w, 400, "请指定要对比的两个版本")
		return
	}
	fromRev, err := a.store.GetRevision(f.ID, fromVer)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "历史版本不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取历史版本失败")
		return
	}
	toRev, err := a.store.GetRevision(f.ID, toVer)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "历史版本不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取历史版本失败")
		return
	}
	from := map[string]saveVersionSide{
		f.Name: {Name: f.Name, Size: fromRev.Size, SHA256: fromRev.SHA256, Data: fromRev.Data, HasData: true},
	}
	to := map[string]saveVersionSide{
		f.Name: {Name: f.Name, Size: toRev.Size, SHA256: toRev.SHA256, Data: toRev.Data, HasData: true},
	}
	entries, stats := diffSaveSets(game, a, from, to)
	writeJSON(w, 200, map[string]any{
		"file":  map[string]any{"id": f.ID, "name": f.Name},
		"from":  map[string]any{"version": fromRev.Version, "created_at": fromRev.CreatedAt, "reason": fromRev.Reason},
		"to":    map[string]any{"version": toRev.Version, "created_at": toRev.CreatedAt, "reason": toRev.Reason},
		"files": entries, "stats": stats,
	})
}

// resolveDiffPair fills missing `from`/`to` query versions with sensible
// neighbours from the file's revision list (used by the UI quick-compare).
func (a *App) resolveRevisionDiffVersions(f SaveFile, fromQ, toQ string) (int64, int64, bool) {
	var fromVer, toVer int64
	if fromQ != "" {
		v, err := strconv.ParseInt(fromQ, 10, 64)
		if err != nil || v <= 0 {
			return 0, 0, false
		}
		fromVer = v
	}
	if toQ != "" {
		v, err := strconv.ParseInt(toQ, 10, 64)
		if err != nil || v <= 0 {
			return 0, 0, false
		}
		toVer = v
	}
	if fromVer > 0 && toVer > 0 {
		return fromVer, toVer, true
	}
	revs, err := a.store.ListRevisions(f.ID)
	if err != nil || len(revs) < 2 {
		return 0, 0, false
	}
	if toVer == 0 {
		toVer = revs[0].Version
	}
	if fromVer == 0 {
		fromVer = revs[1].Version
	}
	return fromVer, toVer, true
}
