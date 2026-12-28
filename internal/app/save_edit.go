package app

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"rpgmaker-online/internal/savemeta"
)

type SaveInspectResponse struct {
	Name       string `json:"name"`
	Version    int64  `json:"version"`
	Size       int64  `json:"size"`
	Format     string `json:"format"` // json | text | binary
	Editable   bool   `json:"editable"`
	Document   any    `json:"document,omitempty"`
	Text       string `json:"text,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	HexPreview string `json:"hex_preview,omitempty"`
}

func decodeSaveEditJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func encodeSaveEditJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (a *App) handleSaveInspect(w http.ResponseWriter, r *http.Request, u User, game Game, f SaveFile) {
	resp := SaveInspectResponse{Name: f.Name, Version: f.Version, Size: f.Size}
	raw, decodeErr := decodeSaveJSON(game.Engine, f.Data)
	if decodeErr == nil {
		if doc, err := decodeSaveEditJSON(raw); err == nil {
			resp.Format = "json"
			resp.Editable = true
			resp.Document = doc
			writeJSON(w, 200, resp)
			return
		}
	}
	if utf8.Valid(f.Data) {
		text := string(f.Data)
		const maxPreview = 256 << 10
		if len(text) > maxPreview {
			text = text[:maxPreview]
			resp.Truncated = true
		}
		resp.Format = "text"
		resp.Text = text
		writeJSON(w, 200, resp)
		return
	}
	data := f.Data
	if len(data) > 256 {
		data = data[:256]
	}
	resp.Format = "binary"
	resp.HexPreview = hex.Dump(data)
	writeJSON(w, 200, resp)
}

func splitSaveEditPath(path string) ([]string, bool) {
	path = strings.TrimSpace(path)
	if path == "" || len(path) > 512 {
		return nil, false
	}
	segs := strings.Split(path, ".")
	if len(segs) == 0 || len(segs) > 24 {
		return nil, false
	}
	for _, s := range segs {
		if s == "" {
			return nil, false
		}
	}
	return segs, true
}

func saveEditScalarCompatible(existing, next any) bool {
	switch existing.(type) {
	case string:
		_, ok := next.(string)
		return ok
	case bool:
		_, ok := next.(bool)
		return ok
	case json.Number:
		n, ok := next.(json.Number)
		if !ok {
			return false
		}
		_, err := strconv.ParseFloat(string(n), 64)
		return err == nil
	case nil:
		switch next.(type) {
		case string, bool, json.Number:
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func validateSaveEditValue(v any) bool {
	switch val := v.(type) {
	case nil:
		return true
	case bool:
		return true
	case string:
		return utf8.RuneCountInString(val) <= 10000
	case json.Number:
		f, err := strconv.ParseFloat(string(val), 64)
		return err == nil && f == f && f <= 1e15 && f >= -1e15
	default:
		return false
	}
}

var errSaveEditPath = errors.New("invalid save edit path")

func setSaveEditPath(node any, segs []string, next any) (any, error) {
	if len(segs) == 0 {
		return next, nil
	}
	switch cur := node.(type) {
	case map[string]any:
		key := segs[0]
		existing, ok := cur[key]
		if !ok {
			return node, errNotFound
		}
		if len(segs) == 1 {
			if !saveEditScalarCompatible(existing, next) {
				return node, errors.New("incompatible")
			}
			cur[key] = next
			return cur, nil
		}
		updated, err := setSaveEditPath(existing, segs[1:], next)
		if err != nil {
			return node, err
		}
		cur[key] = updated
		return cur, nil
	case []any:
		idx, err := strconv.Atoi(segs[0])
		if err != nil || idx < 0 || idx >= len(cur) {
			return node, errNotFound
		}
		if len(segs) == 1 {
			if !saveEditScalarCompatible(cur[idx], next) {
				return node, errors.New("incompatible")
			}
			cur[idx] = next
			return cur, nil
		}
		updated, err := setSaveEditPath(cur[idx], segs[1:], next)
		if err != nil {
			return node, err
		}
		cur[idx] = updated
		return cur, nil
	default:
		return node, errNotFound
	}
}

func (a *App) handleSaveEdit(w http.ResponseWriter, r *http.Request, u User, game Game, f SaveFile) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var req struct {
		Path    string `json:"path"`
		Value   any    `json:"value"`
		Version *int64 `json:"version"`
	}
	if err := dec.Decode(&req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	segs, ok := splitSaveEditPath(req.Path)
	if !ok {
		writeError(w, 400, "无效的存档路径")
		return
	}
	if !validateSaveEditValue(req.Value) {
		writeError(w, 400, "无效的编辑值")
		return
	}
	if req.Version == nil || *req.Version != f.Version {
		writeError(w, 409, "存档版本已变化，请刷新后重试")
		return
	}
	raw, err := decodeSaveJSON(game.Engine, f.Data)
	if err != nil {
		writeError(w, 400, "该存档格式不支持编辑")
		return
	}
	doc, err := decodeSaveEditJSON(raw)
	if err != nil {
		writeError(w, 400, "该存档格式不支持编辑")
		return
	}
	updated, err := setSaveEditPath(doc, segs, req.Value)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 400, "存档路径不存在")
			return
		}
		writeError(w, 400, "只能编辑标量字段且类型需与原字段一致")
		return
	}
	rawOut, err := encodeSaveEditJSON(updated)
	if err != nil {
		writeError(w, 500, "保存编辑后的存档失败")
		return
	}
	payload, err := savemeta.EncodeSaveJSON(game.Engine, rawOut)
	if err != nil {
		writeError(w, 500, "保存编辑后的存档失败")
		return
	}
	if int64(len(payload)) > a.gameMaxSaveBytes(game) {
		writeError(w, 413, "存档文件超过大小限制")
		return
	}
	meta, err := a.store.ManagerPutSave(u.ID, game.ID, f.Name, payload, sha256bytes(payload), "edit", a.gameHistoryKeep(game))
	if errors.Is(err, errQuotaExceeded) {
		writeError(w, 413, "超出账号存储配额，无法保存该存档，请联系管理员调整配额")
		return
	}
	if err != nil {
		writeError(w, 500, "保存编辑后的存档失败")
		return
	}
	a.audit(r, &u, "", "save_edit", game.Name+" / "+f.Name+"："+req.Path)
	writeJSON(w, 200, map[string]any{"ok": true, "save": meta})
}
