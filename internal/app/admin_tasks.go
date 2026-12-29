package app

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// AdminTask is the unified view of background jobs from scans, health
// checks, archive uploads and pack conversions.
type AdminTask struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Processed   int    `json:"processed,omitempty"`
	Total       int    `json:"total,omitempty"`
	Failed      int    `json:"failed,omitempty"`
	StartedAt   int64  `json:"started_at"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
	Error       string `json:"error,omitempty"`
	Cancellable bool   `json:"cancellable,omitempty"`
	GameID      int64  `json:"game_id,omitempty"`
}

func normalizeTaskStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "converting", "uploading":
		return "running"
	case "done", "completed":
		return "done"
	case "failed":
		return "failed"
	case "canceled", "cancelled":
		return "canceled"
	default:
		return status
	}
}

func (a *App) collectAdminTasks() []AdminTask {
	out := []AdminTask{}
	for _, job := range a.listGameScanJobs() {
		title := job.Path
		if title == "" {
			title = job.Prefix
		}
		if title == "" {
			title = job.Source
		}
		out = append(out, AdminTask{
			ID: "scan:" + job.ID, Kind: "scan", Title: title,
			Status: normalizeTaskStatus(job.Status), Processed: job.Scanned,
			Total: job.Found, Failed: len(job.Missing),
			StartedAt: job.StartedAt, FinishedAt: job.FinishedAt, Error: job.Error,
			Cancellable: job.Status == "running",
		})
	}

	a.healthJobsMu.Lock()
	healthJobs := make([]*gameHealthJob, 0, len(a.healthJobs))
	for _, job := range a.healthJobs {
		healthJobs = append(healthJobs, job)
	}
	a.healthJobsMu.Unlock()
	for _, job := range healthJobs {
		snap := job.snapshot()
		out = append(out, AdminTask{
			ID: "health:" + snap.ID, Kind: "health", Title: "全部游戏健康检查",
			Status: normalizeTaskStatus(snap.Status), Processed: snap.Checked,
			Failed: snap.Failed, StartedAt: snap.StartedAt, FinishedAt: snap.FinishedAt,
			Error: snap.Error,
		})
	}

	a.metaJobsMu.Lock()
	metaJobs := make([]*metadataRefreshJob, 0, len(a.metaJobs))
	for _, job := range a.metaJobs {
		metaJobs = append(metaJobs, job)
	}
	a.metaJobsMu.Unlock()
	for _, job := range metaJobs {
		snap := job.snapshot()
		out = append(out, AdminTask{
			ID: "metadata:" + snap.ID, Kind: "metadata", Title: "批量刷新游戏元数据",
			Status: normalizeTaskStatus(snap.Status), Processed: snap.Processed, Total: snap.Total,
			Failed: snap.Failed, StartedAt: snap.StartedAt, FinishedAt: snap.FinishedAt, Error: snap.Error,
		})
	}

	packSeen := map[string]bool{}
	for _, job := range a.recentPackJobs(50) {
		id := "pack:" + strconv.FormatInt(job.GameID, 10) + ":" + strconv.FormatInt(job.StartedAt, 10)
		packSeen[id] = true
		out = append(out, AdminTask{
			ID: id, Kind: "pack", Title: job.GameName,
			Status: normalizeTaskStatus(job.Status), Processed: job.ProcessedFiles,
			Total: job.TotalFiles, StartedAt: job.StartedAt, FinishedAt: job.FinishedAt,
			Error: job.Error, GameID: job.GameID,
		})
	}
	a.packMu.Lock()
	activePacks := make([]*packJob, 0, len(a.packJobs))
	for _, job := range a.packJobs {
		activePacks = append(activePacks, job)
	}
	a.packMu.Unlock()
	for _, job := range activePacks {
		snap := job.snapshot()
		id := "pack:" + strconv.FormatInt(snap.GameID, 10) + ":" + strconv.FormatInt(snap.StartedAt, 10)
		if packSeen[id] {
			continue
		}
		packSeen[id] = true
		out = append(out, AdminTask{
			ID: id, Kind: "pack", Title: snap.GameName,
			Status: normalizeTaskStatus(snap.Status), Processed: snap.ProcessedFiles,
			Total: snap.TotalFiles, StartedAt: snap.StartedAt, FinishedAt: snap.FinishedAt,
			Error: snap.Error, GameID: snap.GameID,
			Cancellable: snap.Status == "running",
		})
	}

	uploadSeen := map[string]bool{}
	for _, job := range a.recentArchiveUploadJobs(50) {
		uploadSeen[job.ID] = true
		out = append(out, AdminTask{
			ID: "upload:" + job.ID, Kind: "upload", Title: job.Filename,
			Status: normalizeTaskStatus(job.Status), Processed: job.ProcessedFiles,
			Total: job.TotalFiles, StartedAt: job.StartedAt, FinishedAt: job.FinishedAt,
			Error: job.Error, GameID: job.GameID,
		})
	}
	a.archiveUploadMu.Lock()
	activeUploads := make([]*archiveUploadJob, 0, len(a.archiveUploadJobs))
	for _, job := range a.archiveUploadJobs {
		activeUploads = append(activeUploads, job)
	}
	a.archiveUploadMu.Unlock()
	for _, job := range activeUploads {
		snap := job.snapshot()
		if uploadSeen[snap.ID] {
			continue
		}
		uploadSeen[snap.ID] = true
		out = append(out, AdminTask{
			ID: "upload:" + snap.ID, Kind: "upload", Title: snap.Filename,
			Status: normalizeTaskStatus(snap.Status), Processed: snap.ProcessedFiles,
			Total: snap.TotalFiles, StartedAt: snap.StartedAt, FinishedAt: snap.FinishedAt,
			Error: snap.Error, GameID: snap.GameID,
			Cancellable: snap.Status == "converting",
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (a *App) handleAdminTasks(w http.ResponseWriter, r *http.Request, rest string) {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		qv := r.URL.Query()
		kind := strings.ToLower(strings.TrimSpace(qv.Get("kind")))
		status := strings.ToLower(strings.TrimSpace(qv.Get("status")))
		limit := 100
		if n, err := strconv.Atoi(qv.Get("limit")); err == nil && n > 0 {
			limit = n
		}
		if limit > 200 {
			limit = 200
		}
		all := a.collectAdminTasks()
		counts := map[string]any{
			"total": len(all), "running": 0, "failed": 0,
			"scan": 0, "health": 0, "pack": 0, "upload": 0, "metadata": 0,
		}
		for _, t := range all {
			if t.Status == "running" {
				counts["running"] = counts["running"].(int) + 1
			}
			if t.Status == "failed" {
				counts["failed"] = counts["failed"].(int) + 1
			}
			counts[t.Kind] = counts[t.Kind].(int) + 1
		}
		filtered := make([]AdminTask, 0, len(all))
		for _, t := range all {
			if kind != "" && kind != "all" && t.Kind != kind {
				continue
			}
			if status != "" && status != "all" && t.Status != status {
				continue
			}
			filtered = append(filtered, t)
		}
		if len(filtered) > limit {
			filtered = filtered[:limit]
		}
		writeJSON(w, 200, map[string]any{"tasks": filtered, "counts": counts})
		return
	}
	if strings.Contains(rest, "/") {
		writeError(w, 404, "not found")
		return
	}
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	parts := strings.SplitN(rest, ":", 3)
	if len(parts) < 2 {
		writeError(w, 400, "无效的任务 ID")
		return
	}
	kind, taskID := parts[0], parts[1]
	canceled := false
	switch kind {
	case "scan":
		_, ok, didCancel := a.cancelGameScanJob(taskID)
		if !ok {
			writeError(w, 404, "任务不存在")
			return
		}
		canceled = didCancel
	case "upload":
		canceled = a.cancelArchiveUploadJob(taskID)
	case "pack":
		gameID, err := strconv.ParseInt(taskID, 10, 64)
		if err != nil || gameID <= 0 || len(parts) < 3 {
			writeError(w, 400, "无效的任务 ID")
			return
		}
		startedAt, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || startedAt <= 0 {
			writeError(w, 400, "无效的任务 ID")
			return
		}
		canceled = a.cancelPackJobAt(gameID, startedAt)
	case "health":
		writeError(w, 400, "该任务不支持取消")
		return
	default:
		writeError(w, 400, "无效的任务 ID")
		return
	}
	if !canceled {
		writeError(w, 409, "任务不存在或已结束")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
