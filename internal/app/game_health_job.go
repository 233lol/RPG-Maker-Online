package app

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const gameHealthJobMaxKept = 10

// GameHealthJob reports the progress/result of a background all-games health
// check job.
type GameHealthJob struct {
	ID         string               `json:"id"`
	Status     string               `json:"status"` // running | done | failed
	Checked    int                  `json:"checked"`
	Failed     int                  `json:"failed"`
	StartedAt  int64                `json:"started_at"`
	FinishedAt int64                `json:"finished_at,omitempty"`
	Error      string               `json:"error,omitempty"`
	Health     map[int64]GameHealth `json:"health,omitempty"`
}

type gameHealthJob struct {
	mu     sync.Mutex
	p      GameHealthJob
	cancel context.CancelFunc
}

func (j *gameHealthJob) snapshot() GameHealthJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := j.p
	if j.p.Health != nil {
		out.Health = make(map[int64]GameHealth, len(j.p.Health))
		for k, v := range j.p.Health {
			out.Health[k] = v
		}
	}
	return out
}

func (a *App) cleanupGameHealthJobsLocked() {
	if len(a.healthJobs) <= gameHealthJobMaxKept {
		return
	}
	ids := make([]string, 0, len(a.healthJobs))
	for id, job := range a.healthJobs {
		if job.snapshot().Status != "running" {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		return a.healthJobs[ids[i]].snapshot().StartedAt < a.healthJobs[ids[j]].snapshot().StartedAt
	})
	for len(a.healthJobs) > gameHealthJobMaxKept && len(ids) > 0 {
		delete(a.healthJobs, ids[0])
		ids = ids[1:]
	}
}

func (a *App) startGameHealthJob() GameHealthJob {
	a.healthJobsMu.Lock()
	for _, job := range a.healthJobs {
		if snap := job.snapshot(); snap.Status == "running" {
			a.healthJobsMu.Unlock()
			return snap
		}
	}
	id := randomToken(9)
	ctx, cancel := context.WithCancel(context.Background())
	job := &gameHealthJob{p: GameHealthJob{ID: id, Status: "running", StartedAt: now()}, cancel: cancel}
	if a.healthJobs == nil {
		a.healthJobs = map[string]*gameHealthJob{}
	}
	a.healthJobs[id] = job
	a.cleanupGameHealthJobsLocked()
	a.healthJobsMu.Unlock()

	a.startBackgroundJob(func() {
		defer cancel()
		results, failed := a.runAllGameHealthChecksContext(ctx)
		if ctx.Err() != nil {
			return
		}
		job.mu.Lock()
		job.p.Status = "done"
		job.p.Checked = len(results)
		job.p.Failed = failed
		job.p.Health = results
		job.p.FinishedAt = now()
		job.mu.Unlock()
	})
	return job.snapshot()
}

func (a *App) cancelAllGameHealthJobs() {
	a.healthJobsMu.Lock()
	jobs := make([]*gameHealthJob, 0, len(a.healthJobs))
	for _, job := range a.healthJobs {
		jobs = append(jobs, job)
	}
	a.healthJobsMu.Unlock()
	for _, job := range jobs {
		job.mu.Lock()
		cancel := job.cancel
		job.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

func (a *App) getGameHealthJob(id string) (GameHealthJob, bool) {
	a.healthJobsMu.Lock()
	job := a.healthJobs[id]
	a.healthJobsMu.Unlock()
	if job == nil {
		return GameHealthJob{}, false
	}
	return job.snapshot(), true
}

func (a *App) handleGameHealthJob(w http.ResponseWriter, r *http.Request, rest string) {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		job := a.startGameHealthJob()
		writeJSON(w, 202, map[string]any{"job": job})
		return
	}
	if strings.Contains(rest, "/") {
		writeError(w, 404, "not found")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	job, ok := a.getGameHealthJob(rest)
	if !ok {
		writeError(w, 404, "任务不存在")
		return
	}
	writeJSON(w, 200, map[string]any{"job": job})
}
