package app

import (
	"context"
	"sync"
	"time"
)

const remoteNodeProbeTTL = 15 * time.Second

// RemoteNodeStatus summarizes one configured remote storage node for the
// admin overview and Prometheus metrics.
type RemoteNodeStatus struct {
	BackendID          int64   `json:"backend_id"`
	Name               string  `json:"name"`
	NodeID             string  `json:"node_id"`
	Enabled            bool    `json:"enabled"`
	Online             bool    `json:"online"`
	ConnectMode        string  `json:"connect_mode,omitempty"`
	PackMode           string  `json:"pack_mode,omitempty"`
	ReverseOnline      bool    `json:"reverse_online"`
	ReverseConnectedAt int64   `json:"reverse_connected_at,omitempty"`
	LatencyMs          float64 `json:"latency_ms,omitempty"`
	LastCheckedAt      int64   `json:"last_checked_at,omitempty"`
	LastError          string  `json:"last_error,omitempty"`
	Version            string  `json:"version,omitempty"`
	CacheFiles         int     `json:"cache_files,omitempty"`
	CacheBytes         int64   `json:"cache_bytes,omitempty"`
	CacheMaxBytes      int64   `json:"cache_max_bytes,omitempty"`
}

type remoteNodeProbe struct {
	At         int64
	OK         bool
	LatencyMs  float64
	Error      string
	Version    string
	CacheFiles int
	CacheBytes int64
	CacheMax   int64
}

func (a *App) remoteNodeStatuses(force bool) []RemoteNodeStatus {
	recs, err := a.store.ListStorageBackends()
	if err != nil {
		return []RemoteNodeStatus{}
	}
	type pending struct {
		status RemoteNodeStatus
		cfg    StorageBackendConfig
	}
	items := []*pending{}
	for _, rec := range recs {
		if normalizeStorageBackendKind(rec.Kind) != storageBackendKindRemote {
			continue
		}
		cfg, derr := a.decodeBackendConfig(rec)
		if derr != nil {
			cfg = StorageBackendConfig{}
		}
		items = append(items, &pending{
			cfg: cfg,
			status: RemoteNodeStatus{
				BackendID: rec.ID, Name: rec.Name, NodeID: cfg.NodeID, Enabled: rec.Enabled,
				ConnectMode: cfg.ConnectMode, PackMode: cfg.PackMode,
			},
		})
	}
	var wg sync.WaitGroup
	for _, item := range items {
		if a.nodeHub != nil {
			if since, _, ok := a.nodeHub.sessionStatus(item.cfg.NodeID); ok {
				item.status.ReverseOnline = true
				item.status.ReverseConnectedAt = since.Unix()
			}
		}
		if !item.status.Enabled {
			continue
		}
		wg.Add(1)
		go func(p *pending) {
			defer wg.Done()
			nowTs := time.Now().Unix()
			var probe remoteNodeProbe
			a.nodeProbeMu.Lock()
			if cached, ok := a.nodeProbes[p.status.BackendID]; ok {
				probe = cached
			}
			a.nodeProbeMu.Unlock()
			if force || probe.At == 0 || time.Since(time.Unix(probe.At, 0)) > remoteNodeProbeTTL {
				probe = a.probeRemoteNode(p.status.BackendID, p.cfg)
				a.nodeProbeMu.Lock()
				if a.nodeProbes == nil {
					a.nodeProbes = map[int64]remoteNodeProbe{}
				}
				a.nodeProbes[p.status.BackendID] = probe
				a.nodeProbeMu.Unlock()
			}
			p.status.Online = p.status.ReverseOnline || probe.OK
			p.status.LatencyMs = probe.LatencyMs
			p.status.LastCheckedAt = probe.At
			p.status.LastError = probe.Error
			p.status.Version = probe.Version
			p.status.CacheFiles = probe.CacheFiles
			p.status.CacheBytes = probe.CacheBytes
			p.status.CacheMaxBytes = probe.CacheMax
			_ = nowTs
		}(item)
	}
	wg.Wait()
	out := make([]RemoteNodeStatus, 0, len(items))
	for _, item := range items {
		out = append(out, item.status)
	}
	return out
}

func (a *App) probeRemoteNode(backendID int64, cfg StorageBackendConfig) remoteNodeProbe {
	probe := remoteNodeProbe{At: time.Now().Unix()}
	target, err := a.resolveRemoteTarget(backendID)
	if err != nil {
		probe.Error = err.Error()
		return probe
	}
	client, err := target.client(a)
	if err != nil {
		probe.Error = err.Error()
		return probe
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	info, err := client.Info(ctx)
	probe.LatencyMs = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		probe.Error = nodeStorageErr(err).Error()
		return probe
	}
	probe.OK = true
	probe.Version = info.Version
	probe.CacheFiles = info.CacheFiles
	probe.CacheBytes = info.CacheBytes
	probe.CacheMax = info.CacheMaxBytes
	return probe
}
