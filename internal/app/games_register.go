package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func randomGameKey() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 7)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return "g" + string(b)
}

var saveNameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,127}$`)

func validSaveName(name string) bool {
	if name == "" || len(name) > 512 || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	segments := strings.Split(name, "/")
	if len(segments) > 8 {
		return false
	}
	for _, seg := range segments {
		if seg == "." || seg == ".." || !saveNameRe.MatchString(seg) {
			return false
		}
	}
	return true
}

// RegisterGame registers a game directory (or an s3://bucket/prefix object
// location) without touching any file inside it.
func (a *App) RegisterGame(dir string) (Game, GameCandidate, error) {
	return a.RegisterGameWithBackend(dir, 0)
}

// RegisterGameWithBackend registers a local path, an s3:// reference using
// backendID (0 = environment-configured S3), or an smb:// reference.
func (a *App) RegisterGameWithBackend(dir string, backendID int64) (Game, GameCandidate, error) {
	trimmed := strings.TrimSpace(dir)
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "s3://") {
		kind := directArchiveKindForPath(trimmed)
		switch kind {
		case storageKindPack():
			return a.registerS3ArchiveGameBackend(trimmed, storageKindPack(), backendID)
		case storageKindTar(), storageKindZip(), storageKind7z():
			return a.registerS3ArchiveGameBackend(trimmed, kind, backendID)
		default:
			return a.registerS3GameBackend(trimmed, backendID)
		}
	}
	if strings.HasPrefix(low, "remote://") {
		refID, rel, ok := parseRemoteRef(trimmed)
		if !ok || rel == "" {
			return Game{}, GameCandidate{}, errors.New("无效的远程存储地址")
		}
		if backendID > 0 && backendID != refID {
			return Game{}, GameCandidate{}, errors.New("远程存储地址与所选存储后端不匹配")
		}
		return a.registerRemoteGame(refID, rel)
	}
	if strings.HasPrefix(low, "smb://") {
		refID, rel, ok := parseSMBRef(trimmed)
		if !ok {
			return Game{}, GameCandidate{}, errors.New("无效的 SMB 存储地址")
		}
		if backendID > 0 && backendID != refID {
			return Game{}, GameCandidate{}, errors.New("SMB 存储地址与所选存储后端不匹配")
		}
		if kind := directArchiveKindForPath(rel); kind != "" {
			return a.registerSMBArchiveGame(refID, rel, kind)
		}
		return a.registerSMBGame(refID, rel)
	}
	var localBackendID int64
	var localBackendName string
	var localBackendRoot string
	if backendID > 0 {
		target, err := a.resolveLocalBackendTarget(backendID)
		if err != nil {
			return Game{}, GameCandidate{}, err
		}
		root, err := canonicalPath(target.rootPath)
		if err != nil {
			return Game{}, GameCandidate{}, err
		}
		input, err := canonicalPath(trimmed)
		if err != nil {
			return Game{}, GameCandidate{}, err
		}
		if _, ok := relativeWithinRoot(root, input); !ok {
			return Game{}, GameCandidate{}, errors.New("游戏目录必须位于该本地存储后端根目录内")
		}
		localBackendID, localBackendName, localBackendRoot = target.backendID, target.backendName, root
	}
	c, ok := a.buildCandidate(dir)
	if !ok {
		return Game{}, c, errors.New("未在该目录或压缩包中检测到 RPG Maker MV / MZ 游戏")
	}
	if localBackendID > 0 {
		if _, ok := relativeWithinRoot(localBackendRoot, c.Path); !ok {
			return Game{}, c, errors.New("游戏目录必须位于该本地存储后端根目录内")
		}
		c.StorageBackendID = localBackendID
		c.StorageBackendName = localBackendName
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	kind := normalizeStorageKind(c.StorageKind)
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := c.Path
	webRoot := filepath.Join(c.Path, filepath.FromSlash(c.WebRoot))
	if isArchiveStorageKind(kind) {
		webRoot = packPathDisplay(rootPath, webPrefix)
	}
	var g Game
	var err error
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     webRoot,
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: kind,
			BackendID:   localBackendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	// For API callers "Already" distinguishes pre-existing registrations, so a
	// freshly created game is returned with Already=false.
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerS3ArchiveGameBackend(ref, kind string, backendID int64) (Game, GameCandidate, error) {
	kind = normalizeStorageKind(kind)
	bucket, key, ok := parseS3Ref(ref)
	if !ok || key == "" {
		return Game{}, GameCandidate{}, errors.New("无效的对象存储地址")
	}
	target, targetErr := a.resolveS3Target(backendID)
	if targetErr != nil {
		return Game{}, GameCandidate{}, targetErr
	}
	if !strings.EqualFold(bucket, target.bucket) {
		return Game{}, GameCandidate{}, errors.New("对象存储地址必须使用配置的桶")
	}
	cfgPrefix := target.defaultPrefix
	if cfgPrefix != "" && key != cfgPrefix && !strings.HasPrefix(key, cfgPrefix+"/") {
		return Game{}, GameCandidate{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var c GameCandidate
	var found bool
	if normalizeStorageKind(kind) == storageKindPack() {
		c, found = a.buildS3PackCandidateTarget(ctx, target, bucket, key)
	} else {
		c, found = a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, kind)
	}
	if !found {
		return Game{}, c, errors.New("未在该对象检测到 RPG Maker MV / MZ 游戏压缩包")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalS3Root(bucket, key)
	var g Game
	var err error
	for i := 0; i < 8; i++ {
		keyVal := randomGameKey()
		if _, e := a.store.GetGameByKey(keyVal); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         keyVal,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     packPathDisplay(rootPath, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: kind,
			BackendID:   target.backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerS3GameBackend(ref string, backendID int64) (Game, GameCandidate, error) {
	bucket, prefix, ok := parseS3Ref(ref)
	if !ok {
		return Game{}, GameCandidate{}, errors.New("无效的对象存储地址")
	}
	target, targetErr := a.resolveS3Target(backendID)
	if targetErr != nil {
		return Game{}, GameCandidate{}, targetErr
	}
	if !strings.EqualFold(bucket, target.bucket) {
		return Game{}, GameCandidate{}, errors.New("对象存储地址必须使用配置的桶")
	}
	cfgPrefix := target.defaultPrefix
	if cfgPrefix != "" && prefix != cfgPrefix && !strings.HasPrefix(prefix, cfgPrefix+"/") {
		return Game{}, GameCandidate{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, ok := a.buildS3CandidateTarget(ctx, target, bucket, prefix)
	if !ok {
		return Game{}, c, errors.New("未在该对象前缀检测到 RPG Maker MV / MZ 游戏")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	var g Game
	var err error
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    canonicalS3Root(bucket, prefix),
			WebRoot:     canonicalS3WebRoot(bucket, prefix, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: storageKindS3(),
			BackendID:   target.backendID,
			S3Bucket:    bucket,
			S3Prefix:    prefix,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerSMBGame(backendID int64, rel string) (Game, GameCandidate, error) {
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return Game{}, GameCandidate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	c, ok := a.buildSMBGameCandidate(ctx, target, rel)
	if !ok {
		return Game{}, c, errors.New("未在该 SMB 目录检测到 RPG Maker MV / MZ 游戏")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalSMBRoot(backendID, rel)
	var g Game
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     canonicalSMBWebRoot(backendID, rel, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: storageKindSMB(),
			BackendID:   backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerSMBArchiveGame(backendID int64, rel, kind string) (Game, GameCandidate, error) {
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return Game{}, GameCandidate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	c, ok := a.buildSMBArchiveCandidate(ctx, target, rel, kind)
	if !ok {
		return Game{}, c, errors.New("未在该 SMB 文件检测到 RPG Maker MV / MZ 游戏压缩包")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalSMBRoot(backendID, rel)
	var g Game
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     packPathDisplay(rootPath, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: normalizeStorageKind(kind),
			BackendID:   backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

// RefreshGame re-reads metadata from the original game directory or S3 prefix.
func (a *App) RefreshGame(id int64) (Game, error) {
	g, err := a.store.GetGame(id)
	if err != nil {
		return g, err
	}
	if a.primaryCache != nil {
		a.primaryCache.removeForGame(id)
	}
	var meta scannedMeta
	var ok bool
	var absWeb, webPrefix string
	if isArchiveStorageKind(g.StorageKind) {
		kind := normalizeStorageKind(g.StorageKind)
		if a.packCache != nil {
			a.packCache.clear()
		}
		detectArchive := func(ctx context.Context, src packSource, dirName string) (bool, error) {
			gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", a.cfg.s3CacheEntryLimit())
			if kind == storageKindPack() {
				meta, ok = detectGameFS(ctx, gfs, dirName)
				return ok, nil
			}
			m, found, err := detectDirectArchiveGameFS(ctx, gfs, dirName)
			if err != nil {
				return false, err
			}
			meta, ok = m, found
			return found, nil
		}
		if isPackRootPath(g.RootPath) {
			target, resolveErr := a.resolveS3Target(g.BackendID)
			if resolveErr != nil {
				return g, resolveErr
			}
			bucket, key, refOK := parseS3Ref(g.RootPath)
			if !refOK || key == "" {
				return g, errors.New("对象存储压缩包地址无效")
			}
			if !strings.EqualFold(bucket, target.bucket) {
				return g, fmt.Errorf("%w: bucket mismatch", errStorageUnavailable)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			found, err := detectArchive(ctx, newS3PackSource(target.svc, bucket, key), path.Base(key))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("对象存储中已找不到可识别的游戏压缩包")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(canonicalS3Root(bucket, key), webPrefix)
		} else if isSMBRootPath(g.RootPath) {
			refID, rel, refOK := parseSMBRef(g.RootPath)
			if !refOK || rel == "" {
				return g, errors.New("SMB 压缩包地址无效")
			}
			if g.BackendID > 0 && g.BackendID != refID {
				return g, fmt.Errorf("%w: smb backend mismatch", errStorageUnavailable)
			}
			target, resolveErr := a.resolveSMBTarget(refID)
			if resolveErr != nil {
				return g, resolveErr
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			found, err := detectArchive(ctx, newSMBPackSource(target.svc, rel), path.Base(rel))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("SMB 共享中已找不到可识别的游戏压缩包")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(canonicalSMBRoot(refID, rel), webPrefix)
		} else if isRemoteRootPath(g.RootPath) {
			refID, rel, refOK := parseRemoteRef(g.RootPath)
			if !refOK || rel == "" {
				return g, errors.New("远程压缩包地址无效")
			}
			if g.BackendID > 0 && g.BackendID != refID {
				return g, fmt.Errorf("%w: remote backend mismatch", errStorageUnavailable)
			}
			target, resolveErr := a.resolveRemoteTarget(refID)
			if resolveErr != nil {
				return g, resolveErr
			}
			client, clientErr := target.client(a)
			if clientErr != nil {
				return g, clientErr
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			src := newRemotePackSource(target, client, target.rootName(), rel)
			found, err := detectArchive(ctx, src, path.Base(rel))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("远程存储节点上已找不到可识别的游戏压缩包")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(canonicalRemoteRoot(refID, rel), webPrefix)
		} else {
			root, err := canonicalPath(g.RootPath)
			if err != nil {
				return g, errors.New("原游戏压缩包已不存在")
			}
			st, statErr := os.Stat(root)
			if statErr != nil || !st.Mode().IsRegular() {
				return g, errors.New("原游戏压缩包已不存在")
			}
			found, err := detectArchive(context.Background(), newLocalPackSource(root), filepath.Base(root))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("原压缩包中已找不到可识别的游戏文件")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(root, webPrefix)
		}
	} else if normalizeStorageKind(g.StorageKind) == storageKindS3() {
		target, resolveErr := a.resolveS3Target(g.BackendID)
		if resolveErr != nil {
			return g, resolveErr
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := target.svc.Check(ctx); err != nil {
			return g, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		bucket, prefix := g.S3Bucket, normalizeObjectPrefix(g.S3Prefix)
		if bucket == "" || prefix == "" {
			if b, p, ok := parseS3Ref(g.RootPath); ok {
				if bucket == "" {
					bucket = b
				}
				if prefix == "" {
					prefix = p
				}
			}
		}
		if !strings.EqualFold(bucket, target.bucket) {
			return g, fmt.Errorf("%w: bucket mismatch", errStorageUnavailable)
		}
		target.svc.invalidatePrefix(bucket, prefix)
		dirName := path.Base(prefix)
		if prefix == "" {
			dirName = bucket
		}
		meta, ok = detectGameFS(ctx, newS3GameFS(target.svc, bucket, prefix, ""), dirName)
		if !ok {
			return g, errors.New("对象存储中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = canonicalS3WebRoot(bucket, prefix, webPrefix)
	} else if normalizeStorageKind(g.StorageKind) == storageKindRemote() {
		target, root, rel, err := a.remoteRefForGame(g)
		if err != nil {
			return g, err
		}
		client, err := target.client(a)
		if err != nil {
			return g, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		dirName := path.Base(rel)
		if rel == "" {
			dirName = target.backendName
		}
		meta, ok = detectGameFS(ctx, newRemoteGameFS(client, root, rel, "", target.backendID), dirName)
		if !ok {
			return g, errors.New("存储节点中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = canonicalRemoteWebRoot(target.backendID, rel, webPrefix)
	} else if normalizeStorageKind(g.StorageKind) == storageKindSMB() {
		refID, rel, refOK := parseSMBRef(g.RootPath)
		if !refOK {
			return g, errors.New("SMB 游戏地址无效")
		}
		backendID := g.BackendID
		if backendID <= 0 {
			backendID = refID
		} else if backendID != refID {
			return g, fmt.Errorf("%w: smb backend mismatch", errStorageUnavailable)
		}
		target, resolveErr := a.resolveSMBTarget(backendID)
		if resolveErr != nil {
			return g, resolveErr
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := target.svc.Check(ctx); err != nil {
			return g, err
		}
		dirName := path.Base(rel)
		if rel == "" {
			dirName = target.backendName
		}
		meta, ok = detectGameFS(ctx, newSMBGameFS(target.svc, rel, ""), dirName)
		if !ok {
			return g, errors.New("SMB 共享中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = canonicalSMBWebRoot(backendID, rel, webPrefix)
	} else {
		root, err := canonicalPath(g.RootPath)
		if err != nil {
			return g, errors.New("原目录中已找不到可识别的游戏文件")
		}
		if g.BackendID > 0 || isSMBLocalPath(g.RootPath) {
			if st, statErr := os.Stat(root); statErr != nil || !st.IsDir() {
				return g, fmt.Errorf("%w: %v", errStorageUnavailable, statErr)
			}
		}
		meta, ok = detectGameFS(context.Background(), newLocalGameFS(root, ""), filepath.Base(root))
		if !ok {
			return g, errors.New("原目录中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = filepath.Join(root, filepath.FromSlash(webPrefix))
	}
	name := g.Name
	desc := g.Description
	tags := g.Tags
	enabled := g.Enabled
	if name == "" || name == g.Title {
		name = meta.Name
	}
	if err := a.store.UpdateGameMeta(id, name, meta.Title, meta.Version, meta.IconPath, desc, tags, enabled); err != nil {
		return g, err
	}
	if err := a.store.UpdateGameScanMeta(id, absWeb, webPrefix, metaJSON(map[string]any{"has_icon": meta.HasIcon})); err != nil {
		return g, err
	}
	return a.store.GetGame(id)
}
