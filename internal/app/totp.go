package app

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	totpIssuer        = "RPG Maker Online"
	totpPeriod        = 30
	totpDigits        = 6
	loginChallengeTTL = 5 * time.Minute
)

// UserTOTP is the private two-factor state of a user. It is never serialized.
type UserTOTP struct {
	Secret      string
	Enabled     bool
	Recovery    string
	LastCounter int64
}

func (s *Store) GetUserTOTP(userID int64) (UserTOTP, error) {
	var t UserTOTP
	var enabled int
	err := s.rdb().QueryRow(`SELECT totp_secret,totp_enabled,totp_recovery,totp_last_counter FROM users WHERE id=?`, userID).
		Scan(&t.Secret, &enabled, &t.Recovery, &t.LastCounter)
	if errors.Is(err, sql.ErrNoRows) {
		return t, errNotFound
	}
	t.Enabled = enabled != 0
	return t, err
}

// SetUserTOTPSecret stores a pending (not yet enabled) TOTP secret and clears
// any previous recovery codes.
func (s *Store) SetUserTOTPSecret(userID int64, secret string) error {
	_, err := s.db.Exec(`UPDATE users SET totp_secret=?, totp_enabled=0, totp_recovery='', totp_last_counter=0 WHERE id=?`, secret, userID)
	return err
}

// ConsumeUserTOTPCounter records the matched TOTP time step and reports whether
// it was newer than the last accepted step, preventing replay of a code within
// its validity window.
func (s *Store) ConsumeUserTOTPCounter(userID, counter int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE users SET totp_last_counter=? WHERE id=? AND totp_last_counter < ?`, counter, userID, counter)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// EnableUserTOTP activates a previously stored secret and saves hashed
// single-use recovery codes. counter is the TOTP step verified during
// enrollment and is recorded so the same code cannot be reused at login.
func (s *Store) EnableUserTOTP(userID int64, recovery string, counter int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_enabled=1, totp_recovery=?, totp_last_counter=? WHERE id=? AND totp_secret<>''`, recovery, counter, userID)
	return err
}

func (s *Store) ConsumeUserTOTPRecovery(userID int64, code string) (bool, error) {
	consumed := false
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		var stored string
		var enabled int
		err := tx.QueryRow(`SELECT totp_enabled,totp_recovery FROM users WHERE id=?`, userID).Scan(&enabled, &stored)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if enabled == 0 {
			return nil
		}
		remaining, ok := consumeRecoveryCode(stored, code)
		if !ok {
			return nil
		}
		res, err := tx.Exec(`UPDATE users SET totp_recovery=? WHERE id=? AND totp_recovery=?`, remaining, userID, stored)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		consumed = n > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return consumed, nil
}

var (
	errTOTPChallengeInvalid = errors.New("login challenge invalid or consumed")
	errTOTPCodeInvalid      = errors.New("totp or recovery code invalid")
	errTOTPAccountDisabled  = errors.New("account disabled")
	errTOTPNotEnabled       = errors.New("totp not enabled")
)

// ConsumeTOTPLogin verifies a login challenge and its TOTP/recovery code in a
// single transaction: only one concurrent request can consume the challenge
// and a recovery code, and any failure rolls back both.
func (s *Store) ConsumeTOTPLogin(challengeHash, code string) (userID int64, usedRecovery bool, err error) {
	err = s.withTx(func(tx *sql.Tx) error {
		var uid, expires int64
		err := tx.QueryRow(`SELECT user_id,expires_at FROM login_challenges WHERE token_hash=?`, challengeHash).Scan(&uid, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return errTOTPChallengeInvalid
		}
		if err != nil {
			return err
		}
		if expires < now() {
			return errTOTPChallengeInvalid
		}
		if err := s.lockUserTx(tx, uid); err != nil {
			return err
		}
		var secret, recovery string
		var enabled, disabled int
		var lastCounter int64
		err = tx.QueryRow(`SELECT totp_secret,totp_enabled,totp_recovery,totp_last_counter,disabled FROM users WHERE id=?`, uid).
			Scan(&secret, &enabled, &recovery, &lastCounter, &disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return errTOTPChallengeInvalid
		}
		if err != nil {
			return err
		}
		if disabled != 0 {
			return errTOTPAccountDisabled
		}
		if enabled == 0 || secret == "" {
			return errTOTPNotEnabled
		}
		matched := false
		if len(code) == totpDigits && isAllDigits(code) {
			if counter, ok := verifyTOTPCounter(secret, code, time.Now()); ok && counter > lastCounter {
				res, err := tx.Exec(`UPDATE users SET totp_last_counter=? WHERE id=? AND totp_last_counter < ?`, counter, uid, counter)
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				matched = n > 0
			}
		} else if remaining, ok := consumeRecoveryCode(recovery, code); ok {
			res, err := tx.Exec(`UPDATE users SET totp_recovery=? WHERE id=? AND totp_recovery=?`, remaining, uid, recovery)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n > 0 {
				matched = true
				usedRecovery = true
			}
		}
		if !matched {
			return errTOTPCodeInvalid
		}
		res, err := tx.Exec(`DELETE FROM login_challenges WHERE token_hash=?`, challengeHash)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errTOTPChallengeInvalid
		}
		userID = uid
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return userID, usedRecovery, nil
}

func (s *Store) DisableUserTOTP(userID int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_secret='', totp_enabled=0, totp_recovery='', totp_last_counter=0 WHERE id=?`, userID)
	return err
}

func (s *Store) CreateLoginChallenge(tokenHash string, userID int64, ttl time.Duration) error {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO login_challenges(token_hash,user_id,expires_at,created_at) VALUES(?,?,?,?)`,
		tokenHash, userID, ts+int64(ttl.Seconds()), ts)
	return err
}

func (s *Store) GetLoginChallenge(tokenHash string) (int64, error) {
	var userID, expires int64
	err := s.db.QueryRow(`SELECT user_id,expires_at FROM login_challenges WHERE token_hash=?`, tokenHash).Scan(&userID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNotFound
	}
	if err != nil {
		return 0, err
	}
	if expires < now() {
		_, _ = s.db.Exec(`DELETE FROM login_challenges WHERE token_hash=?`, tokenHash)
		return 0, errNotFound
	}
	return userID, nil
}

func (s *Store) DeleteLoginChallenge(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM login_challenges WHERE token_hash=?`, tokenHash)
	return err
}

func (s *Store) DeleteLoginChallengesByUser(userID int64) {
	_, _ = s.db.Exec(`DELETE FROM login_challenges WHERE user_id=?`, userID)
}

// ---------- TOTP helpers ----------

func generateTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

func decodeTOTPSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return nil, errors.New("empty secret")
	}
	if m := len(s) % 8; m != 0 {
		s += strings.Repeat("=", 8-m)
	}
	return base32.StdEncoding.DecodeString(s)
}

func totpCodeForCounter(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	val := (uint32(sum[off]&0x7f) << 24) | (uint32(sum[off+1]) << 16) | (uint32(sum[off+2]) << 8) | uint32(sum[off+3])
	return fmt.Sprintf("%06d", val%1_000_000)
}

func totpCodeAt(secret string, t time.Time) (string, error) {
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	return totpCodeForCounter(key, uint64(t.Unix()/totpPeriod)), nil
}

// verifyTOTPCounter checks the current time step and one step in either
// direction (to tolerate small clock skew) and returns the matched step.
func verifyTOTPCounter(secret, code string, t time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits || !isAllDigits(code) {
		return 0, false
	}
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return 0, false
	}
	counter := t.Unix() / totpPeriod
	matched := int64(-1)
	for _, delta := range []int64{-1, 0, 1} {
		if counter+delta < 0 {
			continue
		}
		want := totpCodeForCounter(key, uint64(counter+delta))
		if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
			matched = counter + delta
		}
	}
	return matched, matched >= 0
}

func verifyTOTPAt(secret, code string, t time.Time) bool {
	_, ok := verifyTOTPCounter(secret, code, t)
	return ok
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func buildOTPAuthURL(issuer, account, secret string) string {
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + q.Encode()
}

func normalizeRecoveryCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func generateRecoveryCodes() ([]string, string, error) {
	codes := make([]string, 8)
	hashes := make([]string, 0, len(codes))
	for i := range codes {
		b := make([]byte, 5)
		if _, err := rand.Read(b); err != nil {
			return nil, "", err
		}
		raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
		code := raw[:4] + "-" + raw[4:]
		codes[i] = code
		hashes = append(hashes, sha256hex(normalizeRecoveryCode(code)))
	}
	return codes, strings.Join(hashes, ","), nil
}

func consumeRecoveryCode(stored, code string) (string, bool) {
	norm := normalizeRecoveryCode(code)
	if len(norm) < 6 {
		return stored, false
	}
	hash := sha256hex(norm)
	parts := strings.Split(stored, ",")
	kept := make([]string, 0, len(parts))
	found := false
	for _, p := range parts {
		if p == "" {
			continue
		}
		if p == hash && !found {
			found = true
			continue
		}
		kept = append(kept, p)
	}
	if !found {
		return stored, false
	}
	return strings.Join(kept, ","), true
}

// ---------- HTTP handlers ----------

func (a *App) handleLoginTOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "bad origin")
		return
	}
	var req struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	req.Challenge = strings.TrimSpace(req.Challenge)
	req.Code = strings.TrimSpace(req.Code)
	if req.Challenge == "" || req.Code == "" {
		writeError(w, 400, "请输入两步验证码")
		return
	}
	ipKey, _ := loginLimitKeys(a.clientIP(r), "")
	if locked, retry := a.loginLimit.Blocked(ipKey); locked {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, 429, "登录尝试过于频繁，请稍后再试")
		return
	}
	challengeHash := sha256hex(req.Challenge)
	userID, err := a.store.GetLoginChallenge(challengeHash)
	if errors.Is(err, errNotFound) {
		writeError(w, 401, "登录验证已过期，请重新登录")
		return
	}
	if err != nil {
		writeError(w, 500, "数据库错误")
		return
	}
	u, err := a.store.GetUser(userID)
	if err != nil {
		_ = a.store.DeleteLoginChallenge(challengeHash)
		writeError(w, 401, "登录验证已过期，请重新登录")
		return
	}
	if u.Disabled {
		_ = a.store.DeleteLoginChallenge(challengeHash)
		a.audit(r, &u, u.Username, "login_failed", "账号已被禁用")
		writeError(w, 403, "账号已被禁用")
		return
	}
	_, accountKey := loginLimitKeys(a.clientIP(r), u.Username)
	if locked, retry := a.loginLimit.Blocked(accountKey); locked {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, 429, "登录尝试过于频繁，请稍后再试")
		return
	}
	totp, err := a.store.GetUserTOTP(u.ID)
	if err != nil || !totp.Enabled || totp.Secret == "" {
		_ = a.store.DeleteLoginChallenge(challengeHash)
		writeError(w, 401, "该账号未启用两步验证")
		return
	}
	userID, usedRecovery, err := a.store.ConsumeTOTPLogin(challengeHash, req.Code)
	if err != nil {
		switch {
		case errors.Is(err, errTOTPCodeInvalid):
			a.recordLoginFailure(ipKey, accountKey)
			a.audit(r, &u, u.Username, "login_failed", "两步验证码错误")
			writeError(w, 401, "两步验证码不正确")
		case errors.Is(err, errTOTPChallengeInvalid):
			writeError(w, 401, "登录验证已过期，请重新登录")
		case errors.Is(err, errTOTPAccountDisabled):
			a.audit(r, &u, u.Username, "login_failed", "账号已被禁用")
			writeError(w, 403, "账号已被禁用")
		case errors.Is(err, errTOTPNotEnabled):
			writeError(w, 401, "该账号未启用两步验证")
		default:
			writeError(w, 500, "数据库错误")
		}
		return
	}
	a.loginLimit.Clear(ipKey, accountKey)
	a.startManagerSession(w, r, userID)
	detail := requestUserAgent(r) + "（两步验证）"
	if usedRecovery {
		detail = requestUserAgent(r) + "（恢复码）"
	}
	a.audit(r, &u, u.Username, "login", detail)
	resp := map[string]any{"user": u}
	if usedRecovery {
		resp["used_recovery_code"] = true
	}
	writeJSON(w, 200, resp)
}

func (a *App) handleMeTOTP(w http.ResponseWriter, r *http.Request) {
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
	action := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/me/totp/"), "/")
	switch action {
	case "setup":
		totp, err := a.store.GetUserTOTP(u.ID)
		if err != nil {
			writeError(w, 500, "读取两步验证状态失败")
			return
		}
		if totp.Enabled {
			writeError(w, 409, "两步验证已启用，如需更换请先关闭")
			return
		}
		secret, err := generateTOTPSecret()
		if err != nil {
			writeError(w, 500, "生成密钥失败")
			return
		}
		if err := a.store.SetUserTOTPSecret(u.ID, secret); err != nil {
			writeError(w, 500, "保存密钥失败")
			return
		}
		writeJSON(w, 200, map[string]any{
			"secret":      secret,
			"otpauth_url": buildOTPAuthURL(totpIssuer, u.Username, secret),
			"issuer":      totpIssuer,
			"account":     u.Username,
		})
	case "enable":
		var req struct {
			Code string `json:"code"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		code := strings.TrimSpace(req.Code)
		if code == "" {
			writeError(w, 400, "请输入验证码")
			return
		}
		totp, err := a.store.GetUserTOTP(u.ID)
		if err != nil {
			writeError(w, 500, "读取两步验证状态失败")
			return
		}
		if totp.Enabled {
			writeError(w, 409, "两步验证已启用")
			return
		}
		if totp.Secret == "" {
			writeError(w, 400, "请先生成两步验证密钥")
			return
		}
		counter, ok := verifyTOTPCounter(totp.Secret, code, time.Now())
		if !ok {
			writeError(w, 400, "验证码不正确")
			return
		}
		codes, hashes, err := generateRecoveryCodes()
		if err != nil {
			writeError(w, 500, "生成恢复码失败")
			return
		}
		if err := a.store.EnableUserTOTP(u.ID, hashes, counter); err != nil {
			writeError(w, 500, "启用两步验证失败")
			return
		}
		a.audit(r, &u, "", "totp_enable", "启用两步验证")
		writeJSON(w, 200, map[string]any{"ok": true, "recovery_codes": codes})
	case "disable":
		var req struct {
			Password string `json:"password"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if req.Password == "" {
			writeError(w, 400, "请输入当前密码")
			return
		}
		if !verifyPassword(req.Password, u.PasswordHash) {
			writeError(w, 400, "当前密码不正确")
			return
		}
		totp, err := a.store.GetUserTOTP(u.ID)
		if err != nil {
			writeError(w, 500, "读取两步验证状态失败")
			return
		}
		if !totp.Enabled {
			writeError(w, 400, "尚未启用两步验证")
			return
		}
		if err := a.store.DisableUserTOTP(u.ID); err != nil {
			writeError(w, 500, "关闭两步验证失败")
			return
		}
		a.audit(r, &u, "", "totp_disable", "关闭两步验证")
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeError(w, 404, "not found")
	}
}
