package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// AccessToken is a personal API token metadata row. The token secret itself is
// only returned once when it is created; only its SHA-256 hash is stored.
type AccessToken struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Prefix     string   `json:"prefix"`
	Scopes     []string `json:"scopes"`
	ExpiresAt  int64    `json:"expires_at"`
	LastUsedAt int64    `json:"last_used_at"`
	CreatedAt  int64    `json:"created_at"`
	Expired    bool     `json:"expired"`
}

const (
	accessTokenPrefix      = "rmo_pat_"
	accessTokenDisplayLen  = 8
	accessTokenMaxPerUser  = 100
	accessTokenLastUsedTTL = 60
)

var validAccessTokenScopes = map[string]bool{"read": true, "write": true, "admin": true}

type patAuthInfo struct {
	User      User
	TokenID   int64
	TokenHash string
	Scopes    map[string]bool
}

type patAuthContextKey struct{}

func patAuthFromRequest(r *http.Request) (patAuthInfo, bool) {
	info, ok := r.Context().Value(patAuthContextKey{}).(patAuthInfo)
	return info, ok
}

// bearerToken extracts an Authorization: Bearer token from the request.
func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return ""
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func parseAccessTokenScopes(raw []string) ([]string, bool) {
	seen := map[string]bool{}
	for _, s := range raw {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if !validAccessTokenScopes[s] {
			return nil, false
		}
		seen[s] = true
	}
	if len(seen) == 0 {
		seen["read"] = true
	}
	out := make([]string, 0, len(seen))
	for _, s := range []string{"read", "write", "admin"} {
		if seen[s] {
			out = append(out, s)
		}
	}
	return out, true
}

func joinScopes(scopes []string) string {
	return strings.Join(scopes, ",")
}

func splitScopes(raw string) []string {
	out := []string{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func accessTokenDisplayPrefix(token string) string {
	max := len(accessTokenPrefix) + accessTokenDisplayLen
	if len(token) < max {
		max = len(token)
	}
	return token[:max]
}

func (s *Store) CreateAccessToken(userID int64, name, tokenHash, prefix, scopes string, expiresAt int64) (AccessToken, error) {
	ts := now()
	res, err := s.db.Exec(`INSERT INTO access_tokens(user_id,name,token_hash,token_prefix,scopes,expires_at,last_used_at,created_at) VALUES(?,?,?,?,?,?,0,?)`,
		userID, name, tokenHash, prefix, scopes, expiresAt, ts)
	if err != nil {
		return AccessToken{}, err
	}
	id, _ := res.LastInsertId()
	return AccessToken{ID: id, Name: name, Prefix: prefix, Scopes: splitScopes(scopes), ExpiresAt: expiresAt, CreatedAt: ts}, nil
}

func (s *Store) ListAccessTokens(userID int64) ([]AccessToken, error) {
	rows, err := s.rdb().Query(`SELECT id,name,token_prefix,scopes,expires_at,last_used_at,created_at FROM access_tokens WHERE user_id=? ORDER BY id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ts := now()
	out := []AccessToken{}
	for rows.Next() {
		var t AccessToken
		var scopes string
		if err := rows.Scan(&t.ID, &t.Name, &t.Prefix, &scopes, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.Scopes = splitScopes(scopes)
		t.Expired = t.ExpiresAt > 0 && t.ExpiresAt <= ts
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CountAccessTokens(userID int64) (int, error) {
	var n int
	err := s.rdb().QueryRow(`SELECT COUNT(*) FROM access_tokens WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

func (s *Store) DeleteAccessToken(userID, id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM access_tokens WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) DeleteAccessTokenByID(id int64) error {
	_, err := s.db.Exec(`DELETE FROM access_tokens WHERE id=?`, id)
	return err
}

// DeleteAccessTokensByUser revokes all personal access tokens of a user.
func (s *Store) DeleteAccessTokensByUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM access_tokens WHERE user_id=?`, userID)
	return err
}

// GetAccessTokenAuth resolves an active personal access token hash to its user
// and metadata. Expired tokens and deleted users are reported as not found.
func (s *Store) GetAccessTokenAuth(tokenHash string) (patAuthInfo, error) {
	var info patAuthInfo
	var scopes string
	var disabled int
	err := s.rdb().QueryRow(`SELECT t.id,t.scopes,u.id,u.username,u.password_hash,u.role,u.disabled,u.quota_bytes,u.totp_enabled,u.created_at,u.bio
		FROM access_tokens t JOIN users u ON u.id=t.user_id
		WHERE t.token_hash=? AND (t.expires_at=0 OR t.expires_at>?)`, tokenHash, now()).
		Scan(&info.TokenID, &scopes, &info.User.ID, &info.User.Username, &info.User.PasswordHash, &info.User.Role, &disabled, &info.User.QuotaBytes, &info.User.TOTPEnabled, &info.User.CreatedAt, &info.User.Bio)
	if errors.Is(err, sql.ErrNoRows) {
		return info, errNotFound
	}
	if err != nil {
		return info, err
	}
	info.User.Disabled = disabled != 0
	info.TokenHash = tokenHash
	info.Scopes = map[string]bool{}
	for _, s := range splitScopes(scopes) {
		info.Scopes[s] = true
	}
	return info, nil
}

func (s *Store) TouchAccessToken(id int64) {
	ts := now()
	_, _ = s.db.Exec(`UPDATE access_tokens SET last_used_at=? WHERE id=? AND last_used_at < ?`, ts, id, ts-accessTokenLastUsedTTL)
}

// patPathForbidden lists session-only endpoints that a token must not call,
// preventing a leaked token from rotating credentials or minting new tokens.
func patPathForbidden(path string) bool {
	switch path {
	case "/api/v1/logout", "/api/v1/me/password", "/api/v1/me/profile":
		return true
	}
	return strings.HasPrefix(path, "/api/v1/me/totp/") ||
		strings.HasPrefix(path, "/api/v1/me/sessions") ||
		strings.HasPrefix(path, "/api/v1/me/tokens")
}

func patScopeAllows(scope map[string]bool, method, path string) bool {
	if strings.HasPrefix(path, "/api/v1/admin/") {
		return scope["admin"]
	}
	if method == http.MethodGet || method == http.MethodHead {
		return scope["read"] || scope["write"] || scope["admin"]
	}
	return scope["write"] || scope["admin"]
}

// authorizeAccessToken resolves an Authorization: Bearer token for manager API
// requests. It returns the annotated request on success.
func (a *App) authorizeAccessToken(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	tok := bearerToken(r)
	if tok == "" {
		return r, true
	}
	info, err := a.store.GetAccessTokenAuth(sha256hex(tok))
	if err != nil || info.User.Disabled {
		writeError(w, 401, "访问令牌无效或已过期")
		return nil, false
	}
	if patPathForbidden(r.URL.Path) {
		writeError(w, 403, "该接口不支持使用访问令牌")
		return nil, false
	}
	if !patScopeAllows(info.Scopes, r.Method, r.URL.Path) {
		writeError(w, 403, "访问令牌权限不足")
		return nil, false
	}
	a.store.TouchAccessToken(info.TokenID)
	return r.WithContext(context.WithValue(r.Context(), patAuthContextKey{}, info)), true
}

func (a *App) handleMeTokens(w http.ResponseWriter, r *http.Request) {
	if _, viaToken := patAuthFromRequest(r); viaToken {
		writeError(w, 403, "该接口不支持使用访问令牌")
		return
	}
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/me/tokens"), "/")
	switch {
	case rest == "" && r.Method == http.MethodGet:
		tokens, err := a.store.ListAccessTokens(u.ID)
		if err != nil {
			writeError(w, 500, "读取访问令牌失败")
			return
		}
		writeJSON(w, 200, map[string]any{"tokens": tokens})
	case rest == "" && r.Method == http.MethodPost:
		if !a.mutationAllowed(w, r) {
			return
		}
		var req struct {
			Name          string   `json:"name"`
			Scopes        []string `json:"scopes"`
			ExpiresInDays int      `json:"expires_in_days"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		if n := utf8.RuneCountInString(req.Name); n < 1 || n > 64 {
			writeError(w, 400, "令牌名称需为 1-64 个字符")
			return
		}
		scopes, ok := parseAccessTokenScopes(req.Scopes)
		if !ok {
			writeError(w, 400, "无效的令牌权限范围")
			return
		}
		if containsString(scopes, "admin") && u.Role != "admin" {
			writeError(w, 400, "只有管理员可以授予 admin 权限")
			return
		}
		if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
			writeError(w, 400, "令牌有效期无效")
			return
		}
		if n, err := a.store.CountAccessTokens(u.ID); err != nil {
			writeError(w, 500, "创建访问令牌失败")
			return
		} else if n >= accessTokenMaxPerUser {
			writeError(w, 400, "访问令牌数量已达上限")
			return
		}
		token := accessTokenPrefix + randomToken(32)
		hash := sha256hex(token)
		var expiresAt int64
		if req.ExpiresInDays > 0 {
			expiresAt = now() + int64(time.Duration(req.ExpiresInDays)*24*time.Hour/time.Second)
		}
		info, err := a.store.CreateAccessToken(u.ID, req.Name, hash, accessTokenDisplayPrefix(token), joinScopes(scopes), expiresAt)
		if err != nil {
			writeError(w, 500, "创建访问令牌失败")
			return
		}
		a.audit(r, &u, "", "token_create", "创建访问令牌："+req.Name+"（"+joinScopes(scopes)+"）")
		writeJSON(w, 201, map[string]any{"token": token, "access_token": info})
	case rest != "" && r.Method == http.MethodDelete:
		if !a.mutationAllowed(w, r) {
			return
		}
		id, ok := parseID(rest)
		if !ok {
			writeError(w, 400, "无效的令牌 ID")
			return
		}
		found, err := a.store.DeleteAccessToken(u.ID, id)
		if err != nil {
			writeError(w, 500, "撤销访问令牌失败")
			return
		}
		if !found {
			writeError(w, 404, "访问令牌不存在")
			return
		}
		a.audit(r, &u, "", "token_revoke", "撤销访问令牌 #"+strconv.FormatInt(id, 10))
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeError(w, 405, "method not allowed")
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// sortedScopeList returns canonical scopes for API responses.
func sortedScopeList(scopes map[string]bool) []string {
	out := make([]string, 0, len(scopes))
	for s := range scopes {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
