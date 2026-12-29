package app

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const metadataRefreshJobMaxKept = 10

// MetadataRefreshJob reports the progress of a background batch metadata
// refresh across games that have a source URL configured.
type MetadataRefreshJob struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"` // running | done | failed
	Processed  int      `json:"processed"`
	Total      int      `json:"total"`
	Updated    int      `json:"updated"`
	Failed     int      `json:"failed"`
	StartedAt  int64    `json:"started_at"`
	FinishedAt int64    `json:"finished_at,omitempty"`
	Error      string   `json:"error,omitempty"`
	Failures   []string `json:"failures,omitempty"`
}

type metadataRefreshJob struct {
	mu     sync.Mutex
	p      MetadataRefreshJob
	cancel context.CancelFunc
}

func (j *metadataRefreshJob) snapshot() MetadataRefreshJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := j.p
	if len(j.p.Failures) > 0 {
		out.Failures = append([]string(nil), j.p.Failures...)
	}
	return out
}

func (a *App) cleanupMetadataRefreshJobsLocked() {
	if len(a.metaJobs) <= metadataRefreshJobMaxKept {
		return
	}
	ids := make([]string, 0, len(a.metaJobs))
	for id, job := range a.metaJobs {
		if job.snapshot().Status != "running" {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		return a.metaJobs[ids[i]].snapshot().StartedAt < a.metaJobs[ids[j]].snapshot().StartedAt
	})
	for len(a.metaJobs) > metadataRefreshJobMaxKept && len(ids) > 0 {
		delete(a.metaJobs, ids[0])
		ids = ids[1:]
	}
}

func (a *App) startMetadataRefreshJob(ids []int64) (MetadataRefreshJob, error) {
	a.metaJobsMu.Lock()
	for _, job := range a.metaJobs {
		if snap := job.snapshot(); snap.Status == "running" {
			a.metaJobsMu.Unlock()
			return snap, nil
		}
	}
	games, err := a.store.ListGames(false)
	if err != nil {
		a.metaJobsMu.Unlock()
		return MetadataRefreshJob{}, err
	}
	wanted := map[int64]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	targets := make([]Game, 0, len(games))
	for _, g := range games {
		if len(ids) > 0 && !wanted[g.ID] {
			continue
		}
		if strings.TrimSpace(g.SourceURL) == "" {
			continue
		}
		targets = append(targets, g)
	}
	if len(targets) == 0 {
		a.metaJobsMu.Unlock()
		return MetadataRefreshJob{}, errNoMetadataTargets
	}
	id := randomToken(9)
	ctx, cancel := context.WithCancel(context.Background())
	job := &metadataRefreshJob{p: MetadataRefreshJob{ID: id, Status: "running", Total: len(targets), StartedAt: now()}, cancel: cancel}
	if a.metaJobs == nil {
		a.metaJobs = map[string]*metadataRefreshJob{}
	}
	a.metaJobs[id] = job
	a.cleanupMetadataRefreshJobsLocked()
	a.metaJobsMu.Unlock()

	a.startBackgroundJob(func() {
		defer cancel()
		for _, g := range targets {
			if ctx.Err() != nil {
				return
			}
			err := a.batchFetchGameMetadata(ctx, g)
			job.mu.Lock()
			job.p.Processed++
			if err != nil {
				job.p.Failed++
				if len(job.p.Failures) < 20 {
					job.p.Failures = append(job.p.Failures, g.Name+": "+err.Error())
				}
			} else {
				job.p.Updated++
			}
			job.mu.Unlock()
		}
		if ctx.Err() != nil {
			return
		}
		a.clearGameCaches()
		job.mu.Lock()
		job.p.Status = "done"
		job.p.FinishedAt = now()
		job.mu.Unlock()
	})
	return job.snapshot(), nil
}

var errNoMetadataTargets = errNoMetadataTargetsError{}

type errNoMetadataTargetsError struct{}

func (errNoMetadataTargetsError) Error() string {
	return "没有可刷新元数据的游戏（请先设置来源链接）"
}

func (a *App) getMetadataRefreshJob(id string) (MetadataRefreshJob, bool) {
	a.metaJobsMu.Lock()
	job := a.metaJobs[id]
	a.metaJobsMu.Unlock()
	if job == nil {
		return MetadataRefreshJob{}, false
	}
	return job.snapshot(), true
}

func (a *App) handleAdminMetadataRefresh(w http.ResponseWriter, r *http.Request, rest string) {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		var req struct {
			IDs []int64 `json:"ids"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
		}
		if len(req.IDs) > 500 {
			writeError(w, 400, "请选择 1-500 个游戏")
			return
		}
		job, err := a.startMetadataRefreshJob(req.IDs)
		if err != nil {
			if err == errNoMetadataTargets {
				writeError(w, 400, errNoMetadataTargets.Error())
				return
			}
			writeError(w, 500, "启动元数据刷新任务失败")
			return
		}
		writeJSON(w, 202, map[string]any{"job": job})
		return
	}
	if strings.Contains(rest, "/") || r.Method != http.MethodGet {
		writeError(w, 404, "not found")
		return
	}
	job, ok := a.getMetadataRefreshJob(rest)
	if !ok {
		writeError(w, 404, "任务不存在")
		return
	}
	writeJSON(w, 200, map[string]any{"job": job})
}
