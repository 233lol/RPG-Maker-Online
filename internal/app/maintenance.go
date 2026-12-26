package app

import (
	"log"
	"time"
)

// runCleanupMaintenance runs periodic cleanup and retention pruning.
func (a *App) runCleanupMaintenance() {
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if st := a.diskStatus(); st.Checked && st.Low {
		log.Printf("low disk space in data directory: %d MiB free, reserve threshold %d MiB", st.FreeBytes>>20, st.MinFreeBytes>>20)
	}
	if err := a.store.CleanupExpired(); err != nil {
		log.Printf("cleanup expired auth artifacts: %v", err)
	}
	if err := a.store.CleanupOrphanBlobs(); err != nil {
		log.Printf("cleanup orphan save blobs: %v", err)
	}
	if err := a.store.TrimAudit(); err != nil {
		log.Printf("trim audit logs: %v", err)
	}
	a.cleanupExpiredUploads()
	a.cleanupExpiredPackJobs()
	a.cleanupExpiredArchiveUploadJobs()
	a.cleanupExpiredArchiveUploadSessions()
	a.cleanupArchiveUploadTemps(false)
	a.cleanupOrphanGameBackupDirs()
	if a.cfg.TrashRetentionDays > 0 {
		if n, err := a.PurgeExpiredTrash(time.Now()); err != nil {
			log.Printf("purge expired recycle-bin games: %v", err)
		} else if n > 0 {
			log.Printf("purged %d expired recycle-bin game(s)", n)
		}
	}
	if a.cfg.HistoryMaxAgeDays > 0 {
		if n, err := a.store.PruneOldRevisions(time.Duration(a.cfg.HistoryMaxAgeDays)*24*time.Hour, now()); err != nil {
			log.Printf("prune old save revisions: %v", err)
		} else if n > 0 {
			log.Printf("pruned %d old save revision(s)", n)
		}
	}
	if a.cfg.EventRetentionDays > 0 {
		cutoff := time.Now().AddDate(0, 0, -a.cfg.EventRetentionDays).Unix()
		if n, err := a.store.PruneOldEvents(cutoff); err != nil {
			log.Printf("prune old runtime events: %v", err)
		} else if n > 0 {
			log.Printf("pruned %d old runtime event(s)", n)
		}
	}
	if n, m, err := a.store.EnforceRetentionLimits(); err != nil {
		log.Printf("enforce retention limits: %v", err)
	} else if n > 0 || m > 0 {
		log.Printf("retention limits pruned %d automatic snapshot(s) and %d save revision(s)", n, m)
	}
	if a.cfg.PlaytimeRetentionDays > 0 {
		cutoffDay := time.Now().AddDate(0, 0, -a.cfg.PlaytimeRetentionDays).Format("2006-01-02")
		if n, err := a.store.PruneOldPlaytime(cutoffDay); err != nil {
			log.Printf("prune old playtime rows: %v", err)
		} else if n > 0 {
			log.Printf("pruned %d old playtime row(s)", n)
		}
	}
	if a.cfg.AuditRetentionDays > 0 {
		cutoff := time.Now().AddDate(0, 0, -a.cfg.AuditRetentionDays).Unix()
		if n, err := a.store.PruneOldAuditLogs(cutoff); err != nil {
			log.Printf("prune old audit logs: %v", err)
		} else if n > 0 {
			log.Printf("pruned %d old audit log(s)", n)
		}
	}
	a.lastMaintenanceSuccess.Store(now())
}

// runAutoSnapshotMaintenance checks whether automatic save snapshots are due.
func (a *App) runAutoSnapshotMaintenance() {
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.cfg.AutoSnapshotHours <= 0 {
		return
	}
	if n, err := a.RunAutoSnapshots(time.Now()); err != nil {
		log.Printf("automatic save snapshots: %v", err)
	} else if n > 0 {
		log.Printf("created %d automatic save snapshot(s)", n)
	}
}

// runBackupMaintenance checks whether a scheduled database backup is due.
func (a *App) runBackupMaintenance() {
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.cfg.BackupHours <= 0 {
		return
	}
	if path, err := a.RunScheduledBackup(time.Now()); err != nil {
		log.Printf("scheduled database backup: %v", err)
	} else if path != "" {
		log.Printf("database backup written: %s", path)
	}
}
