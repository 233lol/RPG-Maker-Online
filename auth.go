package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	sessionCookie = "rmo_session"
	runtimeCookie = "_rmo_rt"
)

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func sha256hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func sha256bytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

const maxPasswordRunes = 1024

// passwordPolicyError validates a new password against the configured minimum
// length and a defensive upper bound. Existing passwords are never rejected at
// login; the policy applies when passwords are set.
func (a *App) passwordPolicyError(password string) string {
	n := utf8.RuneCountInString(password)
	if n == 0 {
		return "密码不能为空"
	}
	if a.cfg.PasswordMinLength > 0 && n < a.cfg.PasswordMinLength {
		return fmt.Sprintf("密码至少需要 %d 位", a.cfg.PasswordMinLength)
	}
	if n > maxPasswordRunes {
		return fmt.Sprintf("密码过长（最多 %d 位）", maxPasswordRunes)
	}
	return ""
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	const memory = 64 * 1024
	const iterations = 2
	const parallelism = 2
	key := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, memory, iterations, parallelism,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func verifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory, iterations uint32
	var parallelism uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &parallelism); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	code, en := localizeError(msg)
	if lw, ok := w.(interface{ Locale() string }); ok && lw.Locale() == "en" && en != "" {
		msg = en
	}
	writeJSON(w, status, map[string]any{"error": msg, "code": code})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func bearerOrCookie(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func (a *App) setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) gameRuntimeCookie(w http.ResponseWriter, token string, maxAge int, cookiePath string) {
	if cookiePath == "" {
		cookiePath = "/"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     runtimeCookie,
		Value:    token,
		Path:     cookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// currentManagerUser resolves the logged-in manager user from the session cookie.
func (a *App) currentManagerUser(r *http.Request) (User, bool) {
	tok := bearerOrCookie(r)
	if tok == "" {
		return User{}, false
	}
	hash := sha256hex(tok)
	u, err := a.store.GetSessionUser(hash)
	if err != nil || u.Disabled {
		return User{}, false
	}
	a.store.TouchSession(hash)
	return u, true
}

// sameOrigin rejects browser requests whose Origin header points at another site.
// Requests without an Origin header (curl, same-origin GETs) are allowed.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := parseOrigin(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u, r.Host)
}

func parseOrigin(origin string) (string, error) {
	origin = strings.TrimSuffix(origin, "/")
	if i := strings.Index(origin, "://"); i >= 0 {
		origin = origin[i+3:]
	}
	if origin == "" || strings.ContainsAny(origin, "/?#") {
		return "", errors.New("bad origin")
	}
	return origin, nil
}

// ---------- handlers ----------

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	n, err := a.store.CountUsers()
	if err != nil {
		writeError(w, 500, "数据库错误")
		return
	}
	resp := map[string]any{"needs_setup": n == 0, "user": nil, "allow_registration": a.cfg.AllowOpenRegistr, "register_invite_required": a.cfg.RegisterInviteCode != "", "password_min_length": a.cfg.PasswordMinLength}
	if u, ok := a.currentManagerUser(r); ok {
		resp["user"] = u
	}
	writeJSON(w, 200, resp)
}

type credentials struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	InviteCode string `json:"invite_code,omitempty"`
}

func validUsername(s string) bool {
	if len(s) < 3 || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func (a *App) handleSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "bad origin")
		return
	}
	n, err := a.store.CountUsers()
	if err != nil || n > 0 {
		writeError(w, 409, "已完成初始化")
		return
	}
	var req credentials
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !validUsername(req.Username) {
		writeError(w, 400, "用户名需为 3-32 位字母、数字、下划线、横线或点")
		return
	}
	if msg := a.passwordPolicyError(req.Password); msg != "" {
		writeError(w, 400, msg)
		return
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		writeError(w, 500, "密码处理失败")
		return
	}
	u, err := a.store.CreateUser(req.Username, hash, "admin")
	if err != nil {
		writeError(w, 500, "创建账号失败")
		return
	}
	a.startManagerSession(w, r, u.ID)
	a.audit(r, &u, u.Username, "setup", "初始化管理员账号")
	writeJSON(w, 201, map[string]any{"user": u})
}

func requestUserAgent(r *http.Request) string {
	ua := strings.TrimSpace(r.Header.Get("User-Agent"))
	if len(ua) > 300 {
		ua = ua[:300]
	}
	return ua
}

func (a *App) startManagerSession(w http.ResponseWriter, r *http.Request, userID int64) {
	tok := randomToken(32)
	_ = a.store.CreateSession(sha256hex(tok), userID, now()+int64(a.cfg.sessionTTL().Seconds()), a.clientIP(r), requestUserAgent(r))
	a.setSessionCookie(w, tok, int(a.cfg.sessionTTL().Seconds()))
}

const maxLoginAttemptEntries = 10000

type loginAttempt struct {
	fails       int
	last        time.Time
	lockedUntil time.Time
}

// loginBlocked reports whether the IP currently has a temporary login lockout.
func (a *App) loginBlocked(key string) (bool, int) {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	at := a.loginAttempts[key]
	if at == nil || at.lockedUntil.IsZero() {
		return false, 0
	}
	now := time.Now()
	if !now.Before(at.lockedUntil) {
		delete(a.loginAttempts, key)
		return false, 0
	}
	retry := int(at.lockedUntil.Sub(now) / time.Second)
	if at.lockedUntil.Sub(now)%time.Second != 0 {
		retry++
	}
	if retry < 1 {
		retry = 1
	}
	return true, retry
}

func (a *App) recordLoginFailure(key string) {
	if a.cfg.LoginMaxFails <= 0 {
		return
	}
	lockMinutes := a.cfg.LoginLockMinutes
	if lockMinutes < 1 {
		lockMinutes = 5
	}
	lockFor := time.Duration(lockMinutes) * time.Minute
	now := time.Now()
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	if a.loginAttempts == nil {
		a.loginAttempts = map[string]*loginAttempt{}
	}
	if len(a.loginAttempts) > 2000 {
		for k, v := range a.loginAttempts {
			if now.After(v.lockedUntil) && now.Sub(v.last) > lockFor {
				delete(a.loginAttempts, k)
			}
		}
	}
	at := a.loginAttempts[key]
	if at == nil {
		// Keep the in-memory throttle map bounded even under a flood of
		// randomly generated usernames/IPs. Existing buckets keep counting.
		if len(a.loginAttempts) >= maxLoginAttemptEntries {
			return
		}
		at = &loginAttempt{}
		a.loginAttempts[key] = at
	} else if !at.lockedUntil.IsZero() || now.Sub(at.last) > lockFor {
		at.fails = 0
		at.lockedUntil = time.Time{}
	}
	at.fails++
	at.last = now
	if at.fails >= a.cfg.LoginMaxFails {
		at.lockedUntil = now.Add(lockFor)
		at.fails = 0
	}
}

func (a *App) clearLoginAttempts(key string) {
	a.loginMu.Lock()
	delete(a.loginAttempts, key)
	a.loginMu.Unlock()
}

func loginLimitKeys(ip, username string) (string, string) {
	return "ip:" + ip, "acct:" + strings.ToLower(strings.TrimSpace(username))
}

func (a *App) loginBlockedAny(keys ...string) (bool, int) {
	best := 0
	for _, key := range keys {
		if key == "" {
			continue
		}
		if locked, retry := a.loginBlocked(key); locked {
			if retry > best {
				best = retry
			}
		}
	}
	return best > 0, best
}

func (a *App) recordLoginFailures(keys ...string) {
	for _, key := range keys {
		if key != "" {
			a.recordLoginFailure(key)
		}
	}
}

func (a *App) clearLoginKeys(keys ...string) {
	for _, key := range keys {
		if key != "" {
			a.clearLoginAttempts(key)
		}
	}
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "bad origin")
		return
	}
	var req credentials
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	username := strings.TrimSpace(req.Username)
	ipKey, accountKey := loginLimitKeys(a.clientIP(r), username)
	if locked, retry := a.loginBlockedAny(ipKey, accountKey); locked {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, 429, "登录尝试过于频繁，请稍后再试")
		return
	}
	u, err := a.store.GetUserByUsername(username)
	if err != nil || !verifyPassword(req.Password, u.PasswordHash) {
		a.recordLoginFailures(ipKey, accountKey)
		a.audit(r, nil, username, "login_failed", "用户名或密码错误")
		writeError(w, 401, "用户名或密码错误")
		return
	}
	if u.Disabled {
		a.audit(r, nil, u.Username, "login_failed", "账号已被禁用")
		writeError(w, 403, "账号已被禁用")
		return
	}
	totp, err := a.store.GetUserTOTP(u.ID)
	if err != nil {
		writeError(w, 500, "读取两步验证设置失败")
		return
	}
	if totp.Enabled && totp.Secret != "" {
		a.clearLoginKeys(ipKey, accountKey)
		challenge := randomToken(32)
		if err := a.store.CreateLoginChallenge(sha256hex(challenge), u.ID, loginChallengeTTL); err != nil {
			writeError(w, 500, "创建登录验证失败")
			return
		}
		writeJSON(w, 200, map[string]any{"totp_required": true, "challenge": challenge})
		return
	}
	a.clearLoginKeys(ipKey, accountKey)
	a.startManagerSession(w, r, u.ID)
	a.audit(r, &u, u.Username, "login", requestUserAgent(r))
	writeJSON(w, 200, map[string]any{"user": u})
}

// handleChangePassword lets a logged-in user rotate their own password. Other
// manager sessions and all active game runtime sessions are revoked.
func (a *App) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "跨站请求被拒绝")
		return
	}
	u, ok := a.currentManagerUser(r)
	if !ok {
		writeError(w, 401, "未登录或登录已过期")
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if req.OldPassword == "" || req.NewPassword == "" {
		writeError(w, 400, "请填写当前密码和新密码")
		return
	}
	if msg := a.passwordPolicyError(req.NewPassword); msg != "" {
		writeError(w, 400, msg)
		return
	}
	if !verifyPassword(req.OldPassword, u.PasswordHash) {
		writeError(w, 400, "当前密码不正确")
		return
	}
	hash, err := hashPassword(req.NewPassword)
	if err != nil {
		writeError(w, 500, "密码处理失败")
		return
	}
	if err := a.store.UpdateUserPassword(u.ID, hash); err != nil {
		writeError(w, 500, "修改密码失败")
		return
	}
	a.store.DeleteLoginChallengesByUser(u.ID)
	keep := ""
	if tok := bearerOrCookie(r); tok != "" {
		keep = sha256hex(tok)
	}
	_ = a.store.DeleteOtherSessions(u.ID, keep)
	a.store.DeleteRuntimeSessionsByUser(u.ID)
	a.audit(r, &u, "", "password_change", "修改密码并退出其他会话")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "跨站请求被拒绝")
		return
	}
	u, _ := a.currentManagerUser(r)
	if tok := bearerOrCookie(r); tok != "" {
		_ = a.store.DeleteSession(sha256hex(tok))
	}
	if u.ID != 0 {
		a.audit(r, &u, "", "logout", "")
	}
	a.setSessionCookie(w, "", -1)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentManagerUser(r)
	if !ok {
		writeError(w, 401, "未登录")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u})
}

const registerRateWindow = time.Hour
const maxRegisterRateEntries = 5000

// reserveRegistration records a registration attempt for ip and reports whether
// the per-IP hourly limit has been exceeded. The returned retry value is in
// seconds when limited.
func (a *App) reserveRegistration(ip string) (bool, int) {
	if a.cfg.RegisterMaxPerHour <= 0 {
		return false, 0
	}
	if ip == "" {
		ip = "unknown"
	}
	now := time.Now()
	cutoff := now.Add(-registerRateWindow)
	a.registerMu.Lock()
	defer a.registerMu.Unlock()
	if a.registerAttempts == nil {
		a.registerAttempts = map[string][]time.Time{}
	}
	if len(a.registerAttempts) > 2000 {
		for key, times := range a.registerAttempts {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(a.registerAttempts, key)
			}
		}
	}
	kept := a.registerAttempts[ip][:0]
	for _, at := range a.registerAttempts[ip] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= a.cfg.RegisterMaxPerHour {
		a.registerAttempts[ip] = kept
		retry := int(kept[0].Add(registerRateWindow).Sub(now)/time.Second) + 1
		if retry < 1 {
			retry = 1
		}
		return true, retry
	}
	if len(a.registerAttempts[ip]) == 0 && len(a.registerAttempts) >= maxRegisterRateEntries {
		return false, 0
	}
	a.registerAttempts[ip] = append(kept, now)
	return false, 0
}

func (a *App) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.AllowOpenRegistr {
		writeError(w, 403, "未开放注册")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "bad origin")
		return
	}
	var req credentials
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if a.cfg.RegisterInviteCode != "" {
		got := strings.TrimSpace(req.InviteCode)
		if subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.RegisterInviteCode)) != 1 {
			writeError(w, 403, "邀请码无效")
			return
		}
	}
	req.Username = strings.TrimSpace(req.Username)
	if !validUsername(req.Username) {
		writeError(w, 400, "用户名不符合要求")
		return
	}
	if msg := a.passwordPolicyError(req.Password); msg != "" {
		writeError(w, 400, msg)
		return
	}
	if limited, retry := a.reserveRegistration(a.clientIP(r)); limited {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, 429, "注册过于频繁，请稍后再试")
		return
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		writeError(w, 500, "密码处理失败")
		return
	}
	u, err := a.store.CreateUser(req.Username, hash, "user")
	if err != nil {
		writeError(w, 409, "用户名已存在")
		return
	}
	a.startManagerSession(w, r, u.ID)
	a.audit(r, &u, u.Username, "register", "自助注册")
	writeJSON(w, 201, map[string]any{"user": u})
}

func (a *App) handleMeSessions(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentManagerUser(r)
	if !ok {
		writeError(w, 401, "未登录或登录已过期")
		return
	}
	currentHash := ""
	if tok := bearerOrCookie(r); tok != "" {
		currentHash = sha256hex(tok)
	}
	switch r.Method {
	case http.MethodGet:
		list, err := a.store.ListSessions(u.ID, currentHash)
		if err != nil {
			writeError(w, 500, "读取登录设备失败")
			return
		}
		writeJSON(w, 200, map[string]any{"sessions": list})
	case http.MethodDelete:
		if !sameOrigin(r) {
			writeError(w, 403, "跨站请求被拒绝")
			return
		}
		id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/me/sessions/"), "/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 400, "无效的会话 ID")
			return
		}
		if currentHash != "" && id == sessionPublicID(currentHash) {
			writeError(w, 400, "当前设备请使用“退出”按钮退出登录")
			return
		}
		found, err := a.store.DeleteSessionByPublicID(u.ID, id)
		if err != nil {
			writeError(w, 500, "退出该设备失败")
			return
		}
		if !found {
			writeError(w, 404, "登录会话不存在或已失效")
			return
		}
		a.audit(r, &u, "", "session_revoke", "撤销登录会话 "+id)
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeError(w, 405, "method not allowed")
	}
}

type AdminUserView struct {
	User
	StorageUsage
}

func (a *App) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		users, err := a.store.ListUsers()
		if err != nil {
			writeError(w, 500, "读取用户失败")
			return
		}
		usage, _ := a.store.MapUserStorageUsage()
		views := make([]AdminUserView, 0, len(users))
		for _, u := range users {
			views = append(views, AdminUserView{User: u, StorageUsage: usage[u.ID]})
		}
		writeJSON(w, 200, map[string]any{"users": views})
	case http.MethodPost:
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		req.Username = strings.TrimSpace(req.Username)
		if !validUsername(req.Username) {
			writeError(w, 400, "用户名需为 3-32 位字母、数字、下划线、横线或点")
			return
		}
		if msg := a.passwordPolicyError(req.Password); msg != "" {
			writeError(w, 400, msg)
			return
		}
		if req.Role != "admin" {
			req.Role = "user"
		}
		hash, err := hashPassword(req.Password)
		if err != nil {
			writeError(w, 500, "密码处理失败")
			return
		}
		u, err := a.store.CreateUser(req.Username, hash, req.Role)
		if err != nil {
			writeError(w, 409, "用户名已存在")
			return
		}
		me, _ := a.currentManagerUser(r)
		a.audit(r, &me, "", "user_create", fmt.Sprintf("创建用户 %s（角色 %s）", req.Username, req.Role))
		writeJSON(w, 201, map[string]any{"user": u})
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) handleAdminUserByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || len(parts) > 2 {
		writeError(w, 400, "bad id")
		return
	}
	me, _ := a.currentManagerUser(r)
	if len(parts) == 2 && parts[1] == "logout" && r.Method == http.MethodPost {
		if id == me.ID {
			writeError(w, 400, "请在顶部栏退出当前账号")
			return
		}
		target, err := a.store.GetUser(id)
		if err != nil {
			writeError(w, 404, "用户不存在")
			return
		}
		if err := a.store.DeleteSessionsByUser(id); err != nil {
			writeError(w, 500, "退出登录失败")
			return
		}
		a.store.DeleteLoginChallengesByUser(id)
		a.store.DeleteRuntimeSessionsByUser(id)
		a.audit(r, &me, "", "user_force_logout", "强制用户 "+target.Username+" 下线")
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if r.Method == http.MethodPatch {
		var req struct {
			Role       *string `json:"role"`
			Disabled   *bool   `json:"disabled"`
			Password   *string `json:"password"`
			QuotaBytes *int64  `json:"quota_bytes"`
			ResetTOTP  *bool   `json:"reset_totp"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if req.QuotaBytes != nil && *req.QuotaBytes < 0 {
			writeError(w, 400, "存储配额不能为负数")
			return
		}
		target, err := a.store.GetUser(id)
		if err != nil {
			writeError(w, 404, "用户不存在")
			return
		}
		role := target.Role
		if req.Role != nil && (*req.Role == "admin" || *req.Role == "user") {
			role = *req.Role
		}
		disabled := target.Disabled
		if req.Disabled != nil {
			disabled = *req.Disabled
		}
		if target.ID == me.ID && (disabled || role != "admin") {
			writeError(w, 400, "不能禁用自己或移除自己的管理员权限")
			return
		}
		if target.ID == me.ID && req.ResetTOTP != nil && *req.ResetTOTP {
			writeError(w, 400, "请通过顶部栏“两步验证”关闭自己的两步验证")
			return
		}
		hash := ""
		if req.Password != nil {
			if msg := a.passwordPolicyError(*req.Password); msg != "" {
				writeError(w, 400, msg)
				return
			}
			hash, err = hashPassword(*req.Password)
			if err != nil {
				writeError(w, 500, "密码处理失败")
				return
			}
		}
		if err := a.store.UpdateUser(id, role, disabled, hash); err != nil {
			writeError(w, 500, "更新失败")
			return
		}
		if req.QuotaBytes != nil {
			if err := a.store.UpdateUserQuota(id, *req.QuotaBytes); err != nil {
				writeError(w, 500, "更新配额失败")
				return
			}
		}
		if req.ResetTOTP != nil && *req.ResetTOTP {
			if err := a.store.DisableUserTOTP(id); err != nil {
				writeError(w, 500, "重置两步验证失败")
				return
			}
		}
		if disabled {
			a.store.DeleteLoginChallengesByUser(id)
			a.store.DeleteRuntimeSessionsByUser(id)
		}
		if req.Password != nil {
			// Resetting another user's password must also end their existing
			// logins and game runtime sessions.
			a.store.DeleteLoginChallengesByUser(id)
			if id == me.ID {
				if tok := bearerOrCookie(r); tok != "" {
					_ = a.store.DeleteOtherSessions(id, sha256hex(tok))
				}
			} else {
				_ = a.store.DeleteSessionsByUser(id)
			}
			a.store.DeleteRuntimeSessionsByUser(id)
		}
		changes := []string{}
		if role != target.Role {
			changes = append(changes, "角色 "+target.Role+"→"+role)
		}
		if disabled != target.Disabled {
			if disabled {
				changes = append(changes, "禁用账号")
			} else {
				changes = append(changes, "启用账号")
			}
		}
		if req.QuotaBytes != nil {
			changes = append(changes, fmt.Sprintf("配额=%d", *req.QuotaBytes))
		}
		if req.Password != nil {
			changes = append(changes, "重置密码")
		}
		if req.ResetTOTP != nil && *req.ResetTOTP && target.TOTPEnabled {
			changes = append(changes, "重置两步验证")
		}
		if len(changes) > 0 {
			a.audit(r, &me, "", "user_update", "用户 "+target.Username+"："+strings.Join(changes, "，"))
		}
		u, _ := a.store.GetUser(id)
		writeJSON(w, 200, map[string]any{"user": u})
		return
	}
	if r.Method == http.MethodDelete {
		if id == me.ID {
			writeError(w, 400, "不能删除自己")
			return
		}
		target, err := a.store.GetUser(id)
		if err != nil {
			writeError(w, 404, "用户不存在")
			return
		}
		if err := a.store.DeleteUser(id); err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		a.audit(r, &me, "", "user_delete", "删除用户 "+target.Username)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	writeError(w, 405, "method not allowed")
}

// managerURLFromGameHost derives the public manager URL while handling a
// request on a per-game subdomain (where r.Host is the game host).
func (a *App) managerURLFromGameHost(r *http.Request) string {
	if a.cfg.PublicURL != "" {
		return strings.TrimRight(a.cfg.PublicURL, "/")
	}
	port := ""
	if _, p, err := net.SplitHostPort(r.Host); err == nil {
		port = p
	} else if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if _, p, err := net.SplitHostPort(la.String()); err == nil {
			port = p
		}
	}
	return a.cfg.managerFallback(port)
}

// managerURLForGame returns the manager URL for a runtime request. Path-mode
// games share the manager's origin, while host-mode games must derive it from
// the configured base domain.
func (a *App) managerURLForGame(r *http.Request, pathMode bool) string {
	if pathMode {
		return a.managerURL(r)
	}
	return a.managerURLFromGameHost(r)
}

// gamePathBase returns the URL prefix of a game in path mode (without a
// trailing slash), e.g. "/play/gabcdefg".
func (a *App) gamePathBase(key string) string {
	return a.cfg.gamePathPrefix() + "/" + key
}

// gameCookiePath is the cookie Path scope for a game's runtime session.
func gameCookiePath(base string) string {
	if base == "" {
		return "/"
	}
	return base + "/"
}

// gameURLFor builds the per-game origin URL for the current request.
func (a *App) gameOrigin(r *http.Request, key string) string {
	port := a.cfg.GamePort
	if port == "" {
		if _, p, err := net.SplitHostPort(r.Host); err == nil {
			port = p
		} else if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			if _, p, err := net.SplitHostPort(la.String()); err == nil {
				port = p
			}
		}
	}
	if a.cfg.GameScheme == "https" && port == "443" {
		port = ""
	}
	if a.cfg.GameScheme == "http" && port == "80" {
		port = ""
	}
	host := key + "." + a.cfg.GameBaseDomain
	if port != "" {
		host += ":" + port
	}
	return a.cfg.GameScheme + "://" + host
}

// managerURL derives the manager origin, preferring configured PublicURL.
func (a *App) managerURL(r *http.Request) string {
	if a.cfg.PublicURL != "" {
		return strings.TrimRight(a.cfg.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

var _ = time.Now

func (a *App) handleAdminBatchUsers(w http.ResponseWriter, r *http.Request) {
	me, _ := a.currentManagerUser(r)
	var req struct {
		IDs        []int64 `json:"ids"`
		Disabled   *bool   `json:"disabled"`
		QuotaBytes *int64  `json:"quota_bytes"`
		Role       *string `json:"role"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个用户")
		return
	}
	if req.Disabled == nil && req.QuotaBytes == nil && req.Role == nil {
		writeError(w, 400, "没有需要修改的内容")
		return
	}
	if req.QuotaBytes != nil && *req.QuotaBytes < 0 {
		writeError(w, 400, "存储配额不能为负数")
		return
	}
	if req.Role != nil && *req.Role != "admin" && *req.Role != "user" {
		writeError(w, 400, "无效的角色")
		return
	}
	seen := map[int64]bool{}
	updated := 0
	names := []string{}
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		target, err := a.store.GetUser(id)
		if err != nil {
			continue
		}
		if target.ID == me.ID {
			if req.Disabled != nil && *req.Disabled {
				writeError(w, 400, "不能禁用自己")
				return
			}
			if req.Role != nil && *req.Role != "admin" {
				writeError(w, 400, "不能移除自己的管理员权限")
				return
			}
		}
		role := target.Role
		if req.Role != nil {
			role = *req.Role
		}
		disabled := target.Disabled
		if req.Disabled != nil {
			disabled = *req.Disabled
		}
		if err := a.store.UpdateUser(target.ID, role, disabled, ""); err != nil {
			writeError(w, 500, "更新失败："+target.Username)
			return
		}
		if req.QuotaBytes != nil {
			if err := a.store.UpdateUserQuota(target.ID, *req.QuotaBytes); err != nil {
				writeError(w, 500, "更新配额失败："+target.Username)
				return
			}
		}
		if disabled {
			a.store.DeleteLoginChallengesByUser(target.ID)
			a.store.DeleteRuntimeSessionsByUser(target.ID)
		}
		updated++
		names = append(names, target.Username)
	}
	if updated == 0 {
		writeError(w, 404, "没有找到要修改的用户")
		return
	}
	a.audit(r, &me, "", "user_batch_update", fmt.Sprintf("批量更新 %d 个用户：%s", updated, strings.Join(names, "、")))
	writeJSON(w, 200, map[string]any{"updated": updated})
}

func (a *App) handleAdminImportUsers(w http.ResponseWriter, r *http.Request) {
	me, _ := a.currentManagerUser(r)
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	lines := strings.Split(strings.ReplaceAll(req.Text, "\r\n", "\n"), "\n")
	type row struct {
		line     int
		username string
		password string
		role     string
		quota    int64
	}
	existing, err := a.store.ListUsers()
	if err != nil {
		writeError(w, 500, "读取用户失败")
		return
	}
	seen := map[string]bool{}
	for _, u := range existing {
		seen[strings.ToLower(u.Username)] = true
	}
	rows := []row{}
	errs := []string{}
	for i, raw := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ",")
		for j := range fields {
			fields[j] = strings.TrimSpace(fields[j])
		}
		if lineNo == 1 && strings.EqualFold(fields[0], "username") {
			continue
		}
		if len(fields) < 2 {
			errs = append(errs, fmt.Sprintf("第 %d 行：格式应为 username,password[,role[,quota_mb]]", lineNo))
			continue
		}
		username, password := fields[0], fields[1]
		if !validUsername(username) {
			errs = append(errs, fmt.Sprintf("第 %d 行：用户名 %q 需为 3-32 位字母、数字、下划线、横线或点", lineNo, username))
			continue
		}
		if msg := a.passwordPolicyError(password); msg != "" {
			errs = append(errs, fmt.Sprintf("第 %d 行：%s", lineNo, msg))
			continue
		}
		key := strings.ToLower(username)
		if seen[key] {
			errs = append(errs, fmt.Sprintf("第 %d 行：用户名 %q 已存在或重复", lineNo, username))
			continue
		}
		role := "user"
		if len(fields) >= 3 && fields[2] != "" {
			if fields[2] != "admin" && fields[2] != "user" {
				errs = append(errs, fmt.Sprintf("第 %d 行：无效角色 %q", lineNo, fields[2]))
				continue
			}
			role = fields[2]
		}
		var quota int64
		if len(fields) >= 4 && fields[3] != "" {
			mb, err := strconv.ParseFloat(fields[3], 64)
			if err != nil || mb < 0 {
				errs = append(errs, fmt.Sprintf("第 %d 行：无效配额 %q", lineNo, fields[3]))
				continue
			}
			quota = int64(mb * 1024 * 1024)
		}
		seen[key] = true
		rows = append(rows, row{line: lineNo, username: username, password: password, role: role, quota: quota})
	}
	if len(errs) > 0 {
		msgErrs := errs
		if len(msgErrs) > 5 {
			msgErrs = append(append([]string{}, msgErrs[:5]...), fmt.Sprintf("…其余 %d 项错误", len(errs)-5))
		}
		writeJSON(w, 400, map[string]any{"error": "导入数据校验失败：" + strings.Join(msgErrs, "；"), "code": "invalid_import", "errors": errs})
		return
	}
	if len(rows) == 0 {
		writeError(w, 400, "没有可导入的用户")
		return
	}
	if len(rows) > 200 {
		writeError(w, 400, "一次最多导入 200 个用户")
		return
	}
	created := []string{}
	for _, row := range rows {
		hash, err := hashPassword(row.password)
		if err != nil {
			writeError(w, 500, "密码处理失败")
			return
		}
		u, err := a.store.CreateUser(row.username, hash, row.role)
		if err != nil {
			writeError(w, 409, "创建用户失败："+row.username)
			return
		}
		if row.quota > 0 {
			if err := a.store.UpdateUserQuota(u.ID, row.quota); err != nil {
				writeError(w, 500, "设置配额失败："+row.username)
				return
			}
		}
		created = append(created, row.username)
	}
	a.audit(r, &me, "", "user_import", fmt.Sprintf("批量导入 %d 个用户：%s", len(created), strings.Join(created, "、")))
	writeJSON(w, 201, map[string]any{"created": created, "count": len(created)})
}
