package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	gameScanJobRetention  = time.Hour
	gameScanJobTimeout    = 10 * time.Minute
	gameScanJobMaxKept    = 20
	gameScanJobHistoryKey = "scan_job_history"
	gameScanJobHistoryMax = 20
)

var gameScanJobSeq atomic.Uint64

// gameScanJobSignature identifies a scan job's result while ignoring
// registration bookkeeping (game ID/key and already-registered state) and
// timestamps. Re-registering a game or refreshing a scan right after
// registering/removing a game therefore updates the existing history entry
// instead of adding a visually identical duplicate.
func gameScanJobSignature(job GameScanJob) string {
	normalized := job
	normalized.ID = ""
	normalized.StartedAt = 0
	normalized.FinishedAt = 0
	normalized.Scanned = 0
	normalized.Candidates = append([]GameCandidate(nil), job.Candidates...)
	for i := range normalized.Candidates {
		normalized.Candidates[i].Already = false
		normalized.Candidates[i].GameID = 0
		normalized.Candidates[i].GameKey = ""
	}
	b, _ := json.Marshal(normalized)
	return string(b)
}

func (a *App) recordGameScanJobHistory(job GameScanJob) {
	job.Candidates = append([]GameCandidate(nil), job.Candidates...)
	if len(job.Candidates) > 100 {
		job.Candidates = job.Candidates[:100]
	}
	history := a.loadGameScanJobHistory()
	out := make([]GameScanJob, 0, len(history)+1)
	out = append(out, job)
	lastSig := gameScanJobSignature(job)
	for _, h := range history {
		if h.ID == job.ID {
			continue
		}
		sig := gameScanJobSignature(h)
		if sig == lastSig {
			continue
		}
		out = append(out, h)
		lastSig = sig
	}
	if len(out) > gameScanJobHistoryMax {
		out = out[:gameScanJobHistoryMax]
	}
	if b, err := json.Marshal(out); err == nil {
		_ = a.store.SetAppSetting(gameScanJobHistoryKey, string(b))
	}
}

func (a *App) loadGameScanJobHistory() []GameScanJob {
	out := []GameScanJob{}
	raw, err := a.store.GetAppSetting(gameScanJobHistoryKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// listGameScanJobs merges recent in-memory jobs with persisted history.
func (a *App) listGameScanJobs() []GameScanJob {
	byID := map[string]GameScanJob{}
	a.scanJobsMu.Lock()
	for id, job := range a.scanJobs {
		byID[id] = job.snapshot()
	}
	a.scanJobsMu.Unlock()
	for idx, h := range a.loadGameScanJobHistory() {
		if _, ok := byID[h.ID]; ok {
			continue
		}
		// Preserve newest-first persisted order when timestamps have
		// one-second resolution, while in-memory jobs (seq > 0) win ties.
		h.seq = -int64(idx)
		byID[h.ID] = h
	}
	out := make([]GameScanJob, 0, len(byID))
	for _, j := range byID {
		out = append(out, j)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt == out[j].StartedAt {
			if out[i].seq != out[j].seq {
				return out[i].seq > out[j].seq
			}
			return out[i].ID < out[j].ID
		}
		return out[i].StartedAt > out[j].StartedAt
	})
	deduped := make([]GameScanJob, 0, len(out))
	lastSig := ""
	for _, job := range out {
		sig := gameScanJobSignature(job)
		if len(deduped) > 0 && sig == lastSig {
			continue
		}
		deduped = append(deduped, job)
		lastSig = sig
	}
	out = deduped
	if len(out) > gameScanJobMaxKept {
		out = out[:gameScanJobMaxKept]
	}
	return out
}

// gameScanRequest is the JSON body accepted by the scan endpoints.
type gameScanRequest struct {
	Path             string `json:"path"`
	Prefix           string `json:"prefix"`
	Source           string `json:"source"`
	BackendID        int64  `json:"backend_id"`
	StorageBackendID int64  `json:"storage_backend_id"`
}

func (r gameScanRequest) normalizedBackendID() int64 {
	if r.BackendID != 0 {
		return r.BackendID
	}
	return r.StorageBackendID
}

// GameScanMissing describes a registered game whose source could not be found
// while scanning the directory/prefix/backend it belongs to.
type GameScanMissing struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Key         string `json:"key"`
	StorageKind string `json:"storage_kind,omitempty"`
	RootPath    string `json:"root_path,omitempty"`
}

// GameScanJob reports the progress of a background scan started from the admin
// page. Unlike the synchronous /admin/scan endpoint it can be polled, cancelled
// and returns which registered games are missing under the scanned scope.
type GameScanJob struct {
	ID         string            `json:"id"`
	Status     string            `json:"status"` // running | done | failed | canceled
	Source     string            `json:"source"`
	Path       string            `json:"path,omitempty"`
	Prefix     string            `json:"prefix,omitempty"`
	BackendID  int64             `json:"backend_id,omitempty"`
	Scanned    int               `json:"scanned"`
	Found      int               `json:"found"`
	StartedAt  int64             `json:"started_at"`
	FinishedAt int64             `json:"finished_at,omitempty"`
	Candidates []GameCandidate   `json:"candidates"`
	Missing    []GameScanMissing `json:"missing"`
	Error      string            `json:"error,omitempty"`

	seq int64
}

type gameScanJob struct {
	mu     sync.Mutex
	p      GameScanJob
	cancel context.CancelFunc
}

func (j *gameScanJob) update(fn func(*GameScanJob)) {
	j.mu.Lock()
	fn(&j.p)
	j.mu.Unlock()
}

func (j *gameScanJob) snapshot() GameScanJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := j.p
	out.Candidates = append([]GameCandidate(nil), j.p.Candidates...)
	out.Missing = append([]GameScanMissing(nil), j.p.Missing...)
	return out
}

type gameScanScope struct {
	source    string
	backendID int64
	localRoot string
	s3Bucket  string
	s3Prefix  string
	smbRel    string
	remoteRel string
}

// scanContextWithTimeout derives a bounded context unless the parent already
// carries a deadline (background scan jobs use their own longer timeout).
func scanContextWithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if _, ok := parent.Deadline(); ok {
		return parent, func() {}
	}
	return context.WithTimeout(parent, d)
}

func normalizeSMBScanRel(raw string) string {
	raw = strings.TrimSpace(raw)
	if isSMBRootPath(raw) {
		if _, p, ok := parseSMBRef(raw); ok {
			return strings.Trim(normalizeExtensionPath(p), "/")
		}
	}
	return strings.Trim(normalizeExtensionPath(raw), "/")
}

// runGameScan executes a scan request with cancellation and progress support.
// It mirrors the synchronous /admin/scan routing and returns the scanned scope
// so callers can detect registered games that disappeared from that scope.
func (a *App) runGameScan(ctx context.Context, req gameScanRequest, progress func(scanned, found int)) (resCands []GameCandidate, resScope gameScanScope, resErr error) {
	defer func() {
		if resErr == nil {
			resCands = a.applyGameScanRules(resCands, resScope)
		}
	}()
	backendID := req.normalizedBackendID()
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if (source == "remote" || source == "node" || source == "agent") && backendID > 0 {
		rel := strings.TrimSpace(req.Path)
		if rel == "" {
			rel = strings.TrimSpace(req.Prefix)
		}
		cands, err := a.ScanRemoteBackendGames(backendID, rel)
		if err != nil {
			return nil, gameScanScope{}, err
		}
		norm := strings.Trim(normalizeExtensionPath(rel), "/")
		if isRemoteRootPath(rel) {
			if _, p, ok := parseRemoteRef(rel); ok {
				norm = strings.Trim(normalizeExtensionPath(p), "/")
			}
		}
		return cands, gameScanScope{source: "remote", backendID: backendID, remoteRel: norm}, nil
	}
	if (source == "smb" || source == "cifs" || source == "network") && backendID > 0 {
		rel := strings.TrimSpace(req.Path)
		if rel == "" {
			rel = strings.TrimSpace(req.Prefix)
		}
		cands, err := a.scanSMBBackendGamesContext(ctx, backendID, rel, progress)
		if err != nil {
			return nil, gameScanScope{}, err
		}
		return cands, gameScanScope{source: "smb", backendID: backendID, smbRel: normalizeSMBScanRel(rel)}, nil
	}
	if backendID > 0 {
		if rt, ok := a.backendRuntimeByID(backendID); ok && rt.rec.Kind == storageBackendKindLocal {
			targetPath := strings.TrimSpace(req.Path)
			if targetPath == "" {
				targetPath = strings.TrimSpace(req.Prefix)
			}
			resolved, target, err := a.resolveLocalBackendScanTarget(backendID, targetPath)
			if err != nil {
				return nil, gameScanScope{}, err
			}
			cands, err := a.scanLocalBackendGamesResolved(ctx, resolved, target, progress)
			if err != nil {
				return nil, gameScanScope{}, err
			}
			return cands, gameScanScope{source: "local", backendID: backendID, localRoot: resolved}, nil
		}
	}
	if source == "smb" || source == "cifs" || source == "network" {
		source = "local"
	}
	if source == "s3" || source == "object" || source == "object_storage" || source == "storage" ||
		(source == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Path)), "s3://")) {
		prefix := strings.TrimSpace(req.Prefix)
		if prefix == "" {
			prefix = strings.TrimSpace(req.Path)
		}
		target, err := a.resolveS3Target(backendID)
		if err != nil {
			return nil, gameScanScope{}, err
		}
		normPrefix, err := resolveS3ScanPrefix(target, prefix)
		if err != nil {
			return nil, gameScanScope{}, err
		}
		cands, err := a.scanS3TargetGamesContext(ctx, target, prefix, progress)
		if err != nil {
			return nil, gameScanScope{}, err
		}
		return cands, gameScanScope{source: "s3", backendID: backendID, s3Bucket: target.bucket, s3Prefix: normPrefix}, nil
	}
	rawPath := strings.TrimSpace(req.Path)
	if rawPath == "" {
		return nil, gameScanScope{}, errors.New("请输入服务器上的游戏目录路径")
	}
	cands, err := a.scanGamesContext(ctx, rawPath, progress)
	if err != nil {
		return nil, gameScanScope{}, err
	}
	root, err := canonicalPath(rawPath)
	if err != nil {
		root = rawPath
	}
	return cands, gameScanScope{source: "local", backendID: backendID, localRoot: root}, nil
}

func gameInScanScope(g Game, scope gameScanScope) bool {
	root := strings.TrimSpace(g.RootPath)
	if root == "" {
		return false
	}
	switch scope.source {
	case "s3":
		if g.BackendID != scope.backendID {
			return false
		}
		bucket, key, ok := parseS3Ref(root)
		if !ok || !strings.EqualFold(bucket, scope.s3Bucket) {
			return false
		}
		if scope.s3Prefix == "" {
			return true
		}
		return key == scope.s3Prefix || strings.HasPrefix(key, scope.s3Prefix+"/")
	case "smb":
		if g.BackendID != scope.backendID {
			return false
		}
		refID, rel, ok := parseSMBRef(root)
		if !ok || refID != scope.backendID {
			return false
		}
		rel = strings.Trim(rel, "/")
		if scope.smbRel == "" {
			return true
		}
		return rel == scope.smbRel || strings.HasPrefix(rel, scope.smbRel+"/")
	case "remote":
		if g.BackendID != scope.backendID {
			return false
		}
		refID, rel, ok := parseRemoteRef(root)
		if !ok || refID != scope.backendID {
			return false
		}
		rel = strings.Trim(rel, "/")
		if scope.remoteRel == "" {
			return true
		}
		return rel == scope.remoteRel || strings.HasPrefix(rel, scope.remoteRel+"/")
	default:
		lower := strings.ToLower(root)
		if strings.HasPrefix(lower, "s3://") || strings.HasPrefix(lower, "smb://") || strings.HasPrefix(lower, "remote://") || isSMBRootPath(root) {
			return false
		}
		gRoot, err := canonicalPath(root)
		if err != nil {
			gRoot = root
		}
		if scope.localRoot == "" {
			return false
		}
		_, ok := relativeWithinRoot(scope.localRoot, gRoot)
		return ok
	}
}

func gameRootKey(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	lower := strings.ToLower(root)
	if !strings.HasPrefix(lower, "s3://") && !strings.HasPrefix(lower, "smb://") && !strings.HasPrefix(lower, "remote://") && !isSMBRootPath(root) {
		if cleaned, err := canonicalPath(root); err == nil {
			root = cleaned
		}
	}
	return root
}

// enrichGameScanResult marks registered candidates whose source metadata
// changed and reports registered games missing from the scanned scope.
func (a *App) enrichGameScanResult(cands []GameCandidate, scope gameScanScope) ([]GameCandidate, []GameScanMissing) {
	games, err := a.store.ListGames(true)
	if err != nil {
		return cands, []GameScanMissing{}
	}
	byID := make(map[int64]Game, len(games))
	present := make(map[string]bool, len(cands))
	for _, g := range games {
		byID[g.ID] = g
	}
	for _, c := range cands {
		present[gameRootKey(c.Path)] = true
	}
	fpGames, _ := a.store.latestContentFingerprints()
	for i := range cands {
		c := &cands[i]
		if c.GameID <= 0 {
			// Detect content duplicates for not-yet-registered candidates by
			// fingerprinting the same key files used for content versions.
			if len(fpGames) > 0 {
				kind := normalizeStorageKind(c.StorageKind)
				webPrefix := webPrefixFromWebRoot(c.WebRoot)
				candGame := Game{
					Engine: c.Engine, RootPath: c.Path, WebRoot: filepath.Join(c.Path, filepath.FromSlash(c.WebRoot)),
					StorageKind: kind, BackendID: c.StorageBackendID, WebPrefix: webPrefix,
				}
				if isArchiveStorageKind(kind) {
					candGame.WebRoot = packPathDisplay(c.Path, webPrefix)
				}
				if fp, err := a.inspectGameContent(candGame); err == nil {
					if existing, ok := fpGames[fp.Fingerprint]; ok {
						c.DuplicateGameID = existing.ID
						c.DuplicateName = existing.Name
						c.DuplicateKey = existing.Key
					}
				}
			}
			continue
		}
		g, ok := byID[c.GameID]
		if !ok {
			continue
		}
		engineChanged := g.Engine != "" && !strings.EqualFold(g.Engine, c.Engine)
		versionChanged := c.Version != "" && g.Version != "" && g.Version != c.Version
		if engineChanged || versionChanged {
			c.Changed = true
		}
	}
	missing := []GameScanMissing{}
	for _, g := range games {
		if present[gameRootKey(g.RootPath)] {
			continue
		}
		if !gameInScanScope(g, scope) {
			continue
		}
		missing = append(missing, GameScanMissing{
			ID:          g.ID,
			Name:        g.Name,
			Key:         g.Key,
			StorageKind: normalizeStorageKind(g.StorageKind),
			RootPath:    g.RootPath,
		})
	}
	sort.Slice(missing, func(i, j int) bool {
		if missing[i].Name == missing[j].Name {
			return missing[i].ID < missing[j].ID
		}
		return strings.ToLower(missing[i].Name) < strings.ToLower(missing[j].Name)
	})
	return cands, missing
}

func gameScanErrorMessage(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "扫描超时"
	case errors.Is(err, errObjectStorageNotConfigured):
		return "对象存储未配置"
	case errors.Is(err, errStorageBackendNotFound):
		return "存储后端不存在"
	case errors.Is(err, errStorageBackendDisabled):
		return "存储后端已停用"
	case isStorageUnavailable(err):
		return "无法访问该存储源"
	default:
		if err == nil {
			return ""
		}
		return err.Error()
	}
}

func (a *App) cleanupExpiredGameScanJobsLocked(cutoff int64) {
	for id, job := range a.scanJobs {
		snap := job.snapshot()
		if snap.Status == "running" {
			continue
		}
		finished := snap.FinishedAt
		if finished == 0 {
			finished = snap.StartedAt
		}
		if finished < cutoff {
			delete(a.scanJobs, id)
		}
	}
	if len(a.scanJobs) <= gameScanJobMaxKept {
		return
	}
	finishedIDs := make([]string, 0, len(a.scanJobs))
	for id, job := range a.scanJobs {
		if job.snapshot().Status != "running" {
			finishedIDs = append(finishedIDs, id)
		}
	}
	sort.Slice(finishedIDs, func(i, j int) bool {
		return a.scanJobs[finishedIDs[i]].snapshot().StartedAt < a.scanJobs[finishedIDs[j]].snapshot().StartedAt
	})
	for len(a.scanJobs) > gameScanJobMaxKept && len(finishedIDs) > 0 {
		delete(a.scanJobs, finishedIDs[0])
		finishedIDs = finishedIDs[1:]
	}
}

func (a *App) startGameScanJob(req gameScanRequest) GameScanJob {
	id := randomToken(9)
	baseCtx, timeoutCancel := context.WithTimeout(context.Background(), gameScanJobTimeout)
	ctx, cancel := context.WithCancel(baseCtx)
	nowTS := now()
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "cifs" || source == "network" {
		source = "smb"
	}
	if source == "node" || source == "agent" {
		source = "remote"
	}
	if source == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Path)), "s3://") {
		source = "s3"
	}
	job := &gameScanJob{
		p: GameScanJob{
			ID:         id,
			Status:     "running",
			Source:     source,
			Path:       strings.TrimSpace(req.Path),
			Prefix:     strings.TrimSpace(req.Prefix),
			BackendID:  req.normalizedBackendID(),
			StartedAt:  nowTS,
			seq:        int64(gameScanJobSeq.Add(1)),
			Candidates: []GameCandidate{},
			Missing:    []GameScanMissing{},
		},
		cancel: cancel,
	}
	a.scanJobsMu.Lock()
	if a.scanJobs == nil {
		a.scanJobs = map[string]*gameScanJob{}
	}
	a.cleanupExpiredGameScanJobsLocked(now() - int64(gameScanJobRetention.Seconds()))
	a.scanJobs[id] = job
	a.scanJobsMu.Unlock()

	a.startBackgroundJob(func() {
		defer timeoutCancel()
		defer cancel()
		progress := func(scanned, found int) {
			job.update(func(j *GameScanJob) {
				j.Scanned = scanned
				j.Found = found
			})
		}
		cands, scope, err := a.runGameScan(ctx, req, progress)
		if ctx.Err() == context.Canceled {
			job.update(func(j *GameScanJob) {
				if j.Status == "running" {
					j.Status = "canceled"
					j.FinishedAt = now()
				}
			})
			a.recordGameScanJobHistory(job.snapshot())
			return
		}
		if err != nil {
			msg := gameScanErrorMessage(err)
			job.update(func(j *GameScanJob) {
				j.Status = "failed"
				j.Error = msg
				j.FinishedAt = now()
			})
			a.recordGameScanJobHistory(job.snapshot())
			return
		}
		cands, missing := a.enrichGameScanResult(cands, scope)
		job.update(func(j *GameScanJob) {
			if j.Status == "canceled" {
				return
			}
			j.Status = "done"
			j.Candidates = cands
			j.Missing = missing
			j.Found = len(cands)
			j.FinishedAt = now()
		})
		a.recordGameScanJobHistory(job.snapshot())
	})
	return job.snapshot()
}

func (a *App) getGameScanJob(id string) (GameScanJob, bool) {
	a.scanJobsMu.Lock()
	job := a.scanJobs[id]
	a.scanJobsMu.Unlock()
	if job == nil {
		return GameScanJob{}, false
	}
	return job.snapshot(), true
}

func (a *App) cancelGameScanJob(id string) (GameScanJob, bool, bool) {
	a.scanJobsMu.Lock()
	job := a.scanJobs[id]
	a.scanJobsMu.Unlock()
	if job == nil {
		return GameScanJob{}, false, false
	}
	snap := job.snapshot()
	if snap.Status != "running" {
		return snap, true, false
	}
	job.update(func(j *GameScanJob) {
		if j.Status == "running" {
			j.Status = "canceled"
			j.FinishedAt = now()
		}
	})
	job.mu.Lock()
	cancel := job.cancel
	job.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return job.snapshot(), true, true
}

// handleGameScanJobs serves /api/v1/admin/scan/jobs and /scan/jobs/{id}.
func (a *App) handleGameScanJobs(w http.ResponseWriter, r *http.Request, rest string) {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"jobs": a.listGameScanJobs()})
			return
		}
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		var req gameScanRequest
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		backendID := req.normalizedBackendID()
		source := strings.ToLower(strings.TrimSpace(req.Source))
		isS3 := source == "s3" || source == "object" || source == "object_storage" || source == "storage" ||
			(source == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Path)), "s3://"))
		isSMBBackend := (source == "smb" || source == "cifs" || source == "network") && backendID > 0
		isRemoteBackend := (source == "remote" || source == "node" || source == "agent") && backendID > 0
		if !isS3 && !isSMBBackend && !isRemoteBackend && backendID == 0 && strings.TrimSpace(req.Path) == "" {
			writeError(w, 400, "请输入服务器上的游戏目录路径")
			return
		}
		job := a.startGameScanJob(req)
		writeJSON(w, 202, map[string]any{"job": job})
		return
	}
	if strings.Contains(rest, "/") {
		writeError(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		job, ok := a.getGameScanJob(rest)
		if !ok {
			writeError(w, 404, "任务不存在")
			return
		}
		writeJSON(w, 200, map[string]any{"job": job})
	case http.MethodDelete:
		job, ok, canceled := a.cancelGameScanJob(rest)
		if !ok {
			writeError(w, 404, "任务不存在")
			return
		}
		if !canceled {
			writeError(w, 409, "扫描任务已结束")
			return
		}
		writeJSON(w, 202, map[string]any{"job": job})
	default:
		writeError(w, 405, "method not allowed")
	}
}

// cancelAllGameScanJobs stops any running scan jobs (used after restoring a
// database snapshot).
func (a *App) cancelAllGameScanJobs() {
	a.scanJobsMu.Lock()
	jobs := make([]*gameScanJob, 0, len(a.scanJobs))
	for _, job := range a.scanJobs {
		jobs = append(jobs, job)
	}
	a.scanJobs = map[string]*gameScanJob{}
	a.scanJobsMu.Unlock()
	for _, job := range jobs {
		job.mu.Lock()
		cancel := job.cancel
		job.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}
