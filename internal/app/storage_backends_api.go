package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type storageBackendInput struct {
	Name          string    `json:"name"`
	Kind          string    `json:"kind"`
	Enabled       *bool     `json:"enabled"`
	Endpoint      string    `json:"endpoint"`
	Region        string    `json:"region"`
	Bucket        string    `json:"bucket"`
	Prefix        string    `json:"prefix"`
	AccessKey     string    `json:"access_key"`
	SecretKey     string    `json:"secret_key"`
	PathStyle     *bool     `json:"path_style"`
	ArchiveDirect *bool     `json:"archive_direct"`
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	Share         string    `json:"share"`
	BasePath      string    `json:"base_path"`
	Username      string    `json:"username"`
	Password      string    `json:"password"`
	Domain        string    `json:"domain"`
	PackLocalTemp *bool     `json:"pack_local_temp"`
	RootPath      string    `json:"root_path"`
	NodeID        string    `json:"node_id"`
	Token         string    `json:"token"`
	OldTokens     *[]string `json:"old_tokens"`
	Root          string    `json:"root"`
	ConnectMode   string    `json:"connect_mode"`
	PackMode      string    `json:"pack_mode"`
	Proxy         string    `json:"proxy"`
	TLSInsecure   *bool     `json:"tls_insecure_skip_verify"`
}

func (in storageBackendInput) applyTo(base StorageBackendConfig, kind string) StorageBackendConfig {
	cfg := base
	switch kind {
	case storageBackendKindS3:
		cfg.Endpoint = in.Endpoint
		cfg.Region = in.Region
		cfg.Bucket = in.Bucket
		cfg.Prefix = in.Prefix
		if strings.TrimSpace(in.AccessKey) != "" {
			cfg.AccessKey = in.AccessKey
		}
		if in.SecretKey != "" {
			cfg.SecretKey = in.SecretKey
		}
		if in.PathStyle != nil {
			cfg.setPathStyle(*in.PathStyle)
		}
		if in.ArchiveDirect != nil {
			v := *in.ArchiveDirect
			cfg.ArchiveDirect = &v
		}
	case storageBackendKindSMB:
		cfg.Host = in.Host
		cfg.Port = in.Port
		cfg.Share = in.Share
		cfg.BasePath = in.BasePath
		if strings.TrimSpace(in.Username) != "" {
			cfg.Username = in.Username
		}
		if in.Password != "" {
			cfg.Password = in.Password
		}
		cfg.Domain = in.Domain
		if in.PackLocalTemp != nil {
			v := *in.PackLocalTemp
			cfg.PackLocalTemp = &v
		}
	case storageBackendKindLocal:
		if strings.TrimSpace(in.RootPath) != "" {
			cfg.RootPath = in.RootPath
		}
	case storageBackendKindRemote:
		cfg.NodeID = in.NodeID
		if strings.TrimSpace(in.Token) != "" {
			cfg.Token = in.Token
		}
		if in.OldTokens != nil {
			cfg.OldTokens = append([]string(nil), (*in.OldTokens)...)
		}
		cfg.Endpoint = in.Endpoint
		cfg.Root = in.Root
		cfg.ConnectMode = in.ConnectMode
		cfg.PackMode = in.PackMode
		cfg.Proxy = in.Proxy
		if in.TLSInsecure != nil {
			cfg.TLSInsecureSkipVerify = *in.TLSInsecure
		}
	}
	return cfg
}

func (a *App) backendGameCounts() map[int64]int {
	counts, err := a.store.StorageBackendUsageCounts()
	if err != nil {
		return map[int64]int{}
	}
	return counts
}

func (a *App) handleAdminStorageBackends(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	rest = strings.Trim(rest, "/")
	if rest == "default" || rest == "primary" {
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			a.setDefaultStorageBackend(w, r, admin)
			return
		}
		writeError(w, 405, "method not allowed")
		return
	}
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			a.listStorageBackends(w)
		case http.MethodPost:
			a.createStorageBackend(w, r, admin)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	parts := strings.Split(rest, "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的存储后端 ID")
		return
	}
	if len(parts) == 2 && parts[1] == "check" && r.Method == http.MethodPost {
		a.checkStorageBackend(w, r, admin, id)
		return
	}
	if len(parts) != 1 {
		writeError(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		a.updateStorageBackend(w, r, admin, id)
	case http.MethodDelete:
		a.deleteStorageBackend(w, r, admin, id)
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) listStorageBackends(w http.ResponseWriter) {
	recs, err := a.store.ListStorageBackends()
	if err != nil {
		writeError(w, 500, "读取存储后端失败")
		return
	}
	counts := a.backendGameCounts()
	defaultID := a.defaultStorageBackendID()
	views := make([]StorageBackendView, 0, len(recs))
	for _, rec := range recs {
		cfg, decodeErr := a.decodeBackendConfig(rec)
		if decodeErr != nil {
			// Do not fail the whole list because one row's ciphertext is corrupt.
			cfg = StorageBackendConfig{}
		}
		v := a.backendView(rec, cfg, counts[rec.ID])
		v.IsDefault = defaultID > 0 && rec.ID == defaultID
		v.IsPrimary = v.IsDefault
		views = append(views, v)
	}
	writeJSON(w, 200, map[string]any{
		"backends": views, "default_backend_id": defaultID, "primary_backend_id": defaultID,
		"storage_secrets_key_source": a.secretCipher.source, "storage_secrets_key_fingerprint": a.secretCipher.fingerprint,
		"dlsite_image_mode": a.dlsiteImageMode(),
	})
}

func (a *App) setDefaultStorageBackend(w http.ResponseWriter, r *http.Request, admin User) {
	var req struct {
		BackendID        int64 `json:"backend_id"`
		StorageBackendID int64 `json:"storage_backend_id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	id := req.BackendID
	if id == 0 {
		id = req.StorageBackendID
	}
	if id < 0 {
		writeError(w, 400, "无效的存储后端 ID")
		return
	}
	if id > 0 {
		rt, ok := a.backendRuntimeByID(id)
		if !ok {
			writeError(w, 404, "存储后端不存在")
			return
		}
		if !rt.rec.Enabled {
			writeError(w, 400, "存储后端已停用")
			return
		}
	}
	if err := a.setDefaultStorageBackendID(id); err != nil {
		writeError(w, 500, "保存主存储后端失败")
		return
	}
	detail := "清除主存储后端"
	if id > 0 {
		detail = "设置主存储后端：" + a.backendName(id)
	}
	a.audit(r, &admin, "", "storage_backend_default", detail)
	writeJSON(w, 200, map[string]any{"default_backend_id": id, "primary_backend_id": id})
}

func (a *App) backendNameTaken(name string, exceptID int64) (bool, error) {
	recs, err := a.store.ListStorageBackends()
	if err != nil {
		return false, err
	}
	for _, rec := range recs {
		if rec.ID != exceptID && strings.EqualFold(strings.TrimSpace(rec.Name), strings.TrimSpace(name)) {
			return true, nil
		}
	}
	return false, nil
}

func (a *App) createStorageBackend(w http.ResponseWriter, r *http.Request, admin User) {
	var in storageBackendInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 64 {
		writeError(w, 400, "存储后端名称不能为空且不能超过 64 个字符")
		return
	}
	kind := normalizeStorageBackendKind(in.Kind)
	if kind != storageBackendKindS3 && kind != storageBackendKindSMB && kind != storageBackendKindLocal && kind != storageBackendKindRemote {
		writeError(w, 400, "不支持的存储后端类型")
		return
	}
	taken, err := a.backendNameTaken(name, 0)
	if err != nil {
		writeError(w, 500, "读取存储后端失败")
		return
	}
	if taken {
		writeError(w, 409, "存储后端名称已存在")
		return
	}
	cfg, err := in.applyTo(StorageBackendConfig{}, kind).normalize(kind)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	configJSON, err := a.encodeBackendConfig(cfg)
	if err != nil {
		writeError(w, 500, "保存存储后端凭据失败")
		return
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	rec, err := a.store.CreateStorageBackend(name, kind, enabled, configJSON)
	if err != nil {
		writeError(w, 500, "创建存储后端失败")
		return
	}
	if err := a.reloadBackends(); err != nil {
		log.Printf("reload storage backends after create failed: %v", err)
	}
	a.clearGameCaches()
	a.audit(r, &admin, "", "storage_backend_create", "创建存储后端："+name+" ("+kind+")")
	writeJSON(w, 200, map[string]any{"backend": a.backendView(rec, cfg, 0)})
}

func (a *App) updateStorageBackend(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	rec, err := a.store.GetStorageBackend(id)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储后端不存在")
			return
		}
		writeError(w, 500, "读取存储后端失败")
		return
	}
	var in storageBackendInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	kind := rec.Kind
	if strings.TrimSpace(in.Kind) != "" {
		requested := normalizeStorageBackendKind(in.Kind)
		if requested != "" && requested != kind {
			writeError(w, 400, "存储后端类型创建后不能修改")
			return
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = rec.Name
	}
	if len([]rune(name)) > 64 {
		writeError(w, 400, "存储后端名称不能为空且不能超过 64 个字符")
		return
	}
	taken, err := a.backendNameTaken(name, id)
	if err != nil {
		writeError(w, 500, "读取存储后端失败")
		return
	}
	if taken {
		writeError(w, 409, "存储后端名称已存在")
		return
	}
	existingCfg, err := a.decodeBackendConfig(rec)
	if err != nil {
		existingCfg = StorageBackendConfig{}
	}
	cfg := in.applyTo(existingCfg, kind)
	cfg, err = cfg.normalize(kind)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	configJSON, err := a.encodeBackendConfig(cfg)
	if err != nil {
		writeError(w, 500, "保存存储后端凭据失败")
		return
	}
	enabled := rec.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if err := a.store.UpdateStorageBackend(id, name, kind, enabled, configJSON); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储后端不存在")
			return
		}
		writeError(w, 500, "更新存储后端失败")
		return
	}
	if err := a.reloadBackends(); err != nil {
		log.Printf("reload storage backends after update failed: %v", err)
	}
	a.clearGameCaches()
	rec.Name, rec.Enabled, rec.ConfigJSON = name, enabled, configJSON
	updated, _ := a.store.GetStorageBackend(id)
	if updated.ID != 0 {
		rec = updated
	}
	counts := a.backendGameCounts()
	a.audit(r, &admin, "", "storage_backend_update", "更新存储后端："+name)
	writeJSON(w, 200, map[string]any{"backend": a.backendView(rec, cfg, counts[id])})
}

func (a *App) deleteStorageBackend(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	rec, err := a.store.GetStorageBackend(id)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储后端不存在")
			return
		}
		writeError(w, 500, "读取存储后端失败")
		return
	}
	count, err := a.store.GameBackendInUse(id)
	if err != nil {
		writeError(w, 500, "读取存储后端失败")
		return
	}
	if count > 0 {
		writeError(w, 409, "仍有游戏使用该存储后端，无法删除")
		return
	}
	if err := a.store.DeleteStorageBackend(id); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "存储后端不存在")
			return
		}
		writeError(w, 500, "删除存储后端失败")
		return
	}
	if err := a.reloadBackends(); err != nil {
		log.Printf("reload storage backends after delete failed: %v", err)
	}
	if a.defaultStorageBackendID() == id {
		if err := a.setDefaultStorageBackendID(0); err != nil {
			log.Printf("clear default storage backend after delete failed: %v", err)
		}
	}
	a.clearGameCaches()
	a.audit(r, &admin, "", "storage_backend_delete", "删除存储后端："+rec.Name)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) checkStorageBackend(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	rt, ok := a.backendRuntimeByID(id)
	if !ok {
		writeError(w, 404, "存储后端不存在")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var err error
	switch rt.rec.Kind {
	case storageBackendKindS3:
		if rt.initErr != nil || rt.s3 == nil {
			err = rt.initErr
			if err == nil {
				err = errStorageUnavailable
			}
		} else {
			err = rt.s3.Check(ctx)
		}
	case storageBackendKindSMB:
		if rt.initErr != nil || rt.smb == nil {
			err = rt.initErr
			if err == nil {
				err = errStorageUnavailable
			}
		} else {
			err = rt.smb.Check(ctx)
		}
	case storageBackendKindLocal:
		if rt.cfg.RootPath == "" {
			err = errStorageUnavailable
		} else if _, statErr := os.Stat(rt.cfg.RootPath); statErr != nil {
			err = fmt.Errorf("无法访问本地目录：%v", statErr)
		}
	case storageBackendKindRemote:
		target, resolveErr := a.resolveRemoteTarget(id)
		if resolveErr != nil {
			err = resolveErr
			break
		}
		client, clientErr := target.client(a)
		if clientErr != nil {
			err = clientErr
			break
		}
		info, infoErr := client.Info(ctx)
		if infoErr != nil {
			err = infoErr
			break
		}
		if root := target.rootName(); root != "" {
			found := false
			for _, r := range info.Roots {
				if r.Name == root {
					found = true
					break
				}
			}
			if !found {
				err = fmt.Errorf("存储节点上不存在根目录：%s", root)
			}
		}
	default:
		err = errStorageBackendNotFound
	}
	resp := map[string]any{"ok": err == nil}
	if err != nil {
		resp["error"] = truncateUTF8(err.Error(), 500)
	}
	a.audit(r, &admin, "", "storage_backend_check", "测试存储后端："+rt.rec.Name)
	writeJSON(w, 200, resp)
}
