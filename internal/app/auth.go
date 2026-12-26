package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/crypto/argon2"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	n, err := a.store.CountUsers()
	if err != nil {
		writeError(w, 500, "数据库错误")
		return
	}
	resp := map[string]any{"needs_setup": n == 0, "user": nil, "allow_registration": a.cfg.AllowOpenRegistr, "register_invite_required": a.cfg.RegisterInviteCode != "", "password_min_length": a.cfg.PasswordMinLength, "version": currentBuildInfo().Version}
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
	u, err := a.store.CreateFirstAdmin(req.Username, hash)
	if errors.Is(err, errSetupAlreadyCompleted) {
		writeError(w, 409, "已完成初始化")
		return
	}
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
