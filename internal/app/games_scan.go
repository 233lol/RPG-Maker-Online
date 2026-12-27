package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

func skipScanDirName(name string) bool {
	low := strings.ToLower(name)
	if strings.HasPrefix(low, ".") {
		return true
	}
	switch low {
	case "node_modules", "www", "js", "save", "img", "audio", "data":
		return true
	}
	return false
}

// ScanGames looks for MV/MZ games in a directory tree, at most two levels deep.
func (a *App) ScanGames(rootPath string) ([]GameCandidate, error) {
	return a.scanGamesContext(context.Background(), rootPath, nil)
}

// scanGamesContext scans a directory tree for games. The optional progress
// callback receives the number of visited entries and detected candidates so
// background jobs can report progress; ctx cancels the walk.
func (a *App) scanGamesContext(ctx context.Context, rootPath string, progress func(scanned, found int)) ([]GameCandidate, error) {
	root, err := canonicalPath(rootPath)
	if err != nil {
		return nil, errors.New("目录不存在")
	}
	st, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("目录不存在")
		}
		return nil, fmt.Errorf("无法访问目录：%v", err)
	}
	if !st.IsDir() {
		return nil, errors.New("不是目录")
	}
	out := []GameCandidate{}
	seen := map[string]bool{}
	scanned := 0
	found := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		scanned++
		if progress != nil && scanned%16 == 0 {
			progress(scanned, found)
		}
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		depth := 0
		if rel != "." {
			depth = len(strings.Split(filepath.ToSlash(rel), "/"))
		}
		if depth > 2 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if depth > 0 && skipScanDirName(d.Name()) {
				return filepath.SkipDir
			}
			if c, ok := a.buildCandidate(p); ok {
				if !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
					found++
				}
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(d.Name())
		if strings.HasPrefix(low, ".") || directArchiveKindForPath(low) == "" {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if c, ok := a.buildCandidate(p); ok {
			if !seen[c.Path] {
				seen[c.Path] = true
				out = append(out, c)
				found++
			}
		}
		return nil
	})
	if progress != nil {
		progress(scanned, found)
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	return out, nil
}

// resolveLocalBackendScanTarget validates a local backend scan target and
// returns the resolved directory to scan.
func (a *App) resolveLocalBackendScanTarget(backendID int64, targetPath string) (string, *localBackendTarget, error) {
	target, err := a.resolveLocalBackendTarget(backendID)
	if err != nil {
		return "", nil, err
	}
	search := target.rootPath
	if raw := strings.TrimSpace(targetPath); raw != "" {
		if filepath.IsAbs(normalizeLocalPathInput(raw)) {
			search = raw
		} else {
			search = filepath.Join(target.rootPath, filepath.FromSlash(normalizeExtensionPath(raw)))
		}
		if _, ok := relativeWithinRoot(target.rootPath, search); !ok {
			return "", nil, errors.New("扫描目录必须位于该本地存储后端根目录内")
		}
	}
	resolved, err := canonicalPath(search)
	if err != nil {
		return "", nil, fmt.Errorf("无法访问目录：%v", err)
	}
	st, err := os.Stat(resolved)
	if err != nil {
		if _, rootErr := os.Stat(target.rootPath); rootErr != nil {
			return "", nil, fmt.Errorf("%w: %v", errStorageUnavailable, rootErr)
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
			return "", nil, errors.New("目录不存在")
		}
		return "", nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	if !st.IsDir() {
		return "", nil, errors.New("不是目录")
	}
	return resolved, target, nil
}

const s3ScanWorkers = 8

// ScanS3Games scans the environment-configured S3 backend.
func (a *App) ScanS3Games(prefix string) ([]GameCandidate, error) {
	return a.ScanS3BackendGames(0, prefix)
}

// ScanS3BackendGames scans an object prefix (defaulting to the backend's
// configured prefix) up to two directory levels deep for MV/MZ games and
// archives. backendID 0 selects the environment-configured S3 backend.
func (a *App) ScanS3BackendGames(backendID int64, prefix string) ([]GameCandidate, error) {
	return a.scanS3BackendGamesContext(context.Background(), backendID, prefix, nil)
}

func (a *App) scanS3BackendGamesContext(parent context.Context, backendID int64, prefix string, progress func(scanned, found int)) ([]GameCandidate, error) {
	target, err := a.resolveS3Target(backendID)
	if err != nil {
		return nil, err
	}
	return a.scanS3TargetGamesContext(parent, target, prefix, progress)
}

// resolveS3ScanPrefix validates and normalizes an S3 scan prefix against the
// target's configured default prefix.
func resolveS3ScanPrefix(target *s3Target, prefix string) (string, error) {
	cfgPrefix := target.defaultPrefix
	raw := strings.TrimSpace(prefix)
	if strings.HasPrefix(strings.ToLower(raw), "s3://") {
		bucket, p, ok := parseS3Ref(raw)
		if !ok || !strings.EqualFold(bucket, target.bucket) {
			return "", errors.New("对象存储地址无效或与配置的桶不一致")
		}
		raw = p
	}
	prefix = normalizeObjectPrefix(raw)
	if cfgPrefix != "" {
		if prefix == "" {
			prefix = cfgPrefix
		} else if prefix != cfgPrefix && !strings.HasPrefix(prefix, cfgPrefix+"/") {
			return "", errors.New("扫描前缀必须位于 RMO_S3_PREFIX 范围内")
		}
	}
	return prefix, nil
}

func (a *App) scanS3TargetGamesContext(parent context.Context, target *s3Target, prefix string, progress func(scanned, found int)) ([]GameCandidate, error) {
	// A read-only scan must not evict hot serving caches for running games.
	// Clearing negative lookups lets newly added objects be discovered.
	target.svc.clearMissingCache()
	prefix, err := resolveS3ScanPrefix(target, prefix)
	if err != nil {
		return nil, err
	}
	bucket := target.bucket
	ctx, cancel := scanContextWithTimeout(parent, 60*time.Second)
	defer cancel()
	type scanNodeResult struct {
		candidate GameCandidate
		ok        bool
		children  []string
		packs     []GameCandidate
		tars      []GameCandidate
		zips      []GameCandidate
		sevens    []GameCandidate
		err       error
	}
	runLevel := func(nodes []string, depth int) ([]scanNodeResult, error) {
		results := make([]scanNodeResult, len(nodes))
		workers := s3ScanWorkers
		if len(nodes) < workers {
			workers = len(nodes)
		}
		if workers < 1 {
			workers = 1
		}
		jobs := make(chan int)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					p := nodes[idx]
					if err := ctx.Err(); err != nil {
						results[idx].err = fmt.Errorf("%w: %v", errStorageUnavailable, err)
						continue
					}
					if c, ok := a.buildS3CandidateTarget(ctx, target, bucket, p); ok {
						results[idx].candidate = c
						results[idx].ok = true
						continue
					}
					if depth >= 2 {
						continue
					}
					listPrefix := ""
					if p != "" {
						listPrefix = p + "/"
					}
					listing, err := target.svc.listChildPrefixesAndArchives(ctx, bucket, listPrefix)
					if err != nil {
						results[idx].err = err
						continue
					}
					children := listing.Prefixes
					if len(listing.Packs) > 0 {
						packs := make([]GameCandidate, 0, len(listing.Packs))
						for _, key := range listing.Packs {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3PackCandidateTarget(ctx, target, bucket, key); ok {
								packs = append(packs, c)
							}
						}
						results[idx].packs = packs
					}
					if len(listing.Tars) > 0 {
						tars := make([]GameCandidate, 0, len(listing.Tars))
						for _, key := range listing.Tars {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, storageKindTar()); ok {
								tars = append(tars, c)
							}
						}
						results[idx].tars = tars
					}
					if len(listing.Zips) > 0 {
						zips := make([]GameCandidate, 0, len(listing.Zips))
						for _, key := range listing.Zips {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, storageKindZip()); ok {
								zips = append(zips, c)
							}
						}
						results[idx].zips = zips
					}
					if len(listing.Sevens) > 0 {
						sevens := make([]GameCandidate, 0, len(listing.Sevens))
						for _, key := range listing.Sevens {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, storageKind7z()); ok {
								sevens = append(sevens, c)
							}
						}
						results[idx].sevens = sevens
					}
					filtered := make([]string, 0, len(children))
					for _, child := range children {
						rel := child
						if p != "" {
							if !strings.HasPrefix(child, p+"/") {
								continue
							}
							rel = strings.TrimPrefix(child, p+"/")
						}
						if rel == "" || strings.Contains(rel, "/") {
							continue
						}
						if skipScanDirName(rel) {
							continue
						}
						filtered = append(filtered, child)
					}
					results[idx].children = filtered
				}
			}()
		}
		for i := range nodes {
			select {
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, ctx.Err())
			case jobs <- i:
			}
		}
		close(jobs)
		wg.Wait()
		return results, nil
	}
	out := []GameCandidate{}
	seen := map[string]bool{}
	pending := []string{prefix}
	scanned := 0
	for depth := 0; depth <= 2 && len(pending) > 0; depth++ {
		results, err := runLevel(pending, depth)
		if err != nil {
			return nil, err
		}
		scanned += len(pending)
		var next []string
		for _, res := range results {
			if res.err != nil {
				return nil, res.err
			}
			for _, pc := range res.packs {
				if !seen[pc.Path] {
					seen[pc.Path] = true
					out = append(out, pc)
				}
			}
			for _, tc := range res.tars {
				if !seen[tc.Path] {
					seen[tc.Path] = true
					out = append(out, tc)
				}
			}
			for _, zc := range res.zips {
				if !seen[zc.Path] {
					seen[zc.Path] = true
					out = append(out, zc)
				}
			}
			for _, sc := range res.sevens {
				if !seen[sc.Path] {
					seen[sc.Path] = true
					out = append(out, sc)
				}
			}
			if res.ok {
				if !seen[res.candidate.Path] {
					seen[res.candidate.Path] = true
					out = append(out, res.candidate)
				}
				continue
			}
			if depth < 2 {
				next = append(next, res.children...)
			}
		}
		pending = next
		if progress != nil {
			progress(scanned, len(out))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// ScanLocalBackendGames scans a configured local-directory backend (optionally
// a subdirectory relative to its root, or an absolute path inside the root).
func (a *App) ScanLocalBackendGames(backendID int64, targetPath string) ([]GameCandidate, error) {
	resolved, target, err := a.resolveLocalBackendScanTarget(backendID, targetPath)
	if err != nil {
		return nil, err
	}
	return a.scanLocalBackendGamesResolved(context.Background(), resolved, target, nil)
}

func (a *App) scanLocalBackendGamesResolved(ctx context.Context, resolved string, target *localBackendTarget, progress func(scanned, found int)) ([]GameCandidate, error) {
	cands, err := a.scanGamesContext(ctx, resolved, progress)
	if err != nil {
		return nil, err
	}
	for i := range cands {
		cands[i].StorageBackendID = target.backendID
		cands[i].StorageBackendName = target.backendName
	}
	return cands, nil
}

// ScanSMBBackendGames scans an SMB backend's base path (and optional
// subdirectory) up to two directory levels deep for MV/MZ games and archives.
func (a *App) ScanSMBBackendGames(backendID int64, rel string) ([]GameCandidate, error) {
	return a.scanSMBBackendGamesContext(context.Background(), backendID, rel, nil)
}

func (a *App) scanSMBBackendGamesContext(parent context.Context, backendID int64, rel string, progress func(scanned, found int)) ([]GameCandidate, error) {
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(rel)
	if isSMBRootPath(raw) {
		refID, p, ok := parseSMBRef(raw)
		if !ok || refID != backendID {
			return nil, errors.New("无效的 SMB 地址或与存储后端不匹配")
		}
		rel = p
	} else {
		rel = strings.Trim(normalizeExtensionPath(raw), "/")
	}
	ctx, cancel := scanContextWithTimeout(parent, 60*time.Second)
	defer cancel()
	out := []GameCandidate{}
	seen := map[string]bool{}
	pending := []string{rel}
	scanned := 0
	for depth := 0; depth <= 2 && len(pending) > 0; depth++ {
		next := []string{}
		for _, node := range pending {
			if err := ctx.Err(); err != nil {
				if ctxErr := parent.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
			}
			scanned++
			if progress != nil {
				progress(scanned, len(out))
			}
			if c, ok := a.buildSMBGameCandidate(ctx, target, node); ok {
				if !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
				}
				continue
			}
			entries, err := target.svc.List(ctx, node)
			if err != nil {
				if storageErrorIsNotFound(err) {
					continue
				}
				return nil, err
			}
			for _, entry := range entries {
				if entry.IsDir {
					if skipScanDirName(entry.Name) {
						continue
					}
					if depth < 2 {
						next = append(next, joinGameRel(node, entry.Name))
					}
					continue
				}
				kind := directArchiveKindForPath(entry.Name)
				if kind == "" {
					continue
				}
				child := joinGameRel(node, entry.Name)
				if c, ok := a.buildSMBArchiveCandidate(ctx, target, child, kind); ok && !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
				}
			}
		}
		pending = next
	}
	if progress != nil {
		progress(scanned, len(out))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}
