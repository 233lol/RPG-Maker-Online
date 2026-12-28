package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"rpgmaker-online/internal/otp"
)

func TestTOTPEnrollmentAndLoginFlow(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	post := func(path string, body any, cookies []*http.Cookie) *http.Response {
		t.Helper()
		return env.request(http.MethodPost, "localhost", path, jsonBody(t, body), cookies, headers)
	}
	decode := func(res *http.Response, v any) {
		t.Helper()
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}

	// Setup returns a secret and otpauth URL.
	res := post("/api/v1/me/totp/setup", map[string]any{}, []*http.Cookie{env.cookie})
	if res.StatusCode != 200 {
		t.Fatalf("totp setup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var setup struct {
		Secret     string `json:"secret"`
		OTPAuthURL string `json:"otpauth_url"`
		Account    string `json:"account"`
	}
	decode(res, &setup)
	if setup.Secret == "" || !strings.Contains(setup.OTPAuthURL, "secret="+setup.Secret) || setup.Account != "admin" {
		t.Fatalf("unexpected setup payload: %+v", setup)
	}
	codeNow := func() string {
		t.Helper()
		c, err := otp.CodeAt(setup.Secret, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Wrong code cannot enable.
	res = post("/api/v1/me/totp/enable", map[string]string{"code": "000000"}, []*http.Cookie{env.cookie})
	if res.StatusCode != 400 {
		t.Fatalf("wrong enable code status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Correct code enables and returns one-time recovery codes.
	res = post("/api/v1/me/totp/enable", map[string]string{"code": codeNow()}, []*http.Cookie{env.cookie})
	if res.StatusCode != 200 {
		t.Fatalf("totp enable status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var enabled struct {
		OK            bool     `json:"ok"`
		RecoveryCodes []string `json:"recovery_codes"`
	}
	decode(res, &enabled)
	if !enabled.OK || len(enabled.RecoveryCodes) != 8 {
		t.Fatalf("unexpected enable payload: %+v", enabled)
	}
	recoveryCodes := enabled.RecoveryCodes
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	resetCounter := func() {
		t.Helper()
		if _, err := env.store.db.Exec(`UPDATE users SET totp_last_counter=0 WHERE id=?`, admin.ID); err != nil {
			t.Fatal(err)
		}
	}

	// /me reflects the enabled flag, but never leaks the secret.
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{env.cookie}, nil)
	var me struct {
		User map[string]any `json:"user"`
	}
	decode(res, &me)
	if me.User["totp_enabled"] != true {
		t.Fatalf("/me totp_enabled=%v, want true", me.User["totp_enabled"])
	}
	if _, leaked := me.User["totp_secret"]; leaked {
		t.Fatal("/me leaked totp_secret")
	}

	// Password login now returns a challenge instead of a session cookie.
	creds := map[string]string{"username": "admin", "password": "password123"}
	res = post("/api/v1/login", creds, nil)
	if res.StatusCode != 200 {
		t.Fatalf("password login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var challengeResp struct {
		TOTPRequired bool   `json:"totp_required"`
		Challenge    string `json:"challenge"`
	}
	cookies := res.Cookies()
	decode(res, &challengeResp)
	if !challengeResp.TOTPRequired || challengeResp.Challenge == "" {
		t.Fatalf("expected TOTP challenge, got %+v", challengeResp)
	}
	if findCookie(cookies, sessionCookie) != nil {
		t.Fatal("password login issued a session cookie before TOTP verification")
	}
	challenge := challengeResp.Challenge

	// Wrong code is rejected; challenge stays usable.
	res = post("/api/v1/login/totp", map[string]string{"challenge": challenge, "code": "000000"}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("wrong totp login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Correct code completes login and issues a session cookie. Reuse the exact
	// code string below so the replay assertion is not sensitive to a 30-second
	// TOTP step boundary.
	resetCounter()
	loginCode := codeNow()
	res = post("/api/v1/login/totp", map[string]string{"challenge": challenge, "code": loginCode}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("totp login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var loginResp struct {
		User map[string]any `json:"user"`
	}
	loginCookie := findCookie(res.Cookies(), sessionCookie)
	decode(res, &loginResp)
	if loginCookie == nil || loginResp.User["username"] != "admin" {
		t.Fatalf("totp login did not issue session: cookie=%v resp=%+v", loginCookie, loginResp)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{loginCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("/me with TOTP session status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Challenge is single-use.
	res = post("/api/v1/login/totp", map[string]string{"challenge": challenge, "code": loginCode}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("reused challenge status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// The same TOTP code cannot be replayed on a fresh challenge.
	res = post("/api/v1/login", creds, nil)
	var replayResp struct {
		Challenge string `json:"challenge"`
	}
	decode(res, &replayResp)
	res = post("/api/v1/login/totp", map[string]string{"challenge": replayResp.Challenge, "code": loginCode}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("replayed TOTP code status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Recovery code works once (case-insensitive, dash-tolerant).
	res = post("/api/v1/login", creds, nil)
	var challengeResp2 struct {
		Challenge string `json:"challenge"`
	}
	decode(res, &challengeResp2)
	res = post("/api/v1/login/totp", map[string]string{"challenge": challengeResp2.Challenge, "code": strings.ToLower(recoveryCodes[0])}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("recovery login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var recoveryResp struct {
		UsedRecoveryCode bool `json:"used_recovery_code"`
	}
	decode(res, &recoveryResp)
	if !recoveryResp.UsedRecoveryCode {
		t.Fatal("recovery login did not report used_recovery_code")
	}

	res = post("/api/v1/login", creds, nil)
	var challengeResp3 struct {
		Challenge string `json:"challenge"`
	}
	decode(res, &challengeResp3)
	res = post("/api/v1/login/totp", map[string]string{"challenge": challengeResp3.Challenge, "code": recoveryCodes[0]}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("reused recovery code status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// The failed attempt did not consume the challenge; a valid TOTP still works.
	resetCounter()
	res = post("/api/v1/login/totp", map[string]string{"challenge": challengeResp3.Challenge, "code": codeNow()}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("totp login after failed recovery status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Disable requires the current password.
	res = post("/api/v1/me/totp/disable", map[string]string{"password": "wrong"}, []*http.Cookie{loginCookie})
	if res.StatusCode != 400 {
		t.Fatalf("disable wrong password status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = post("/api/v1/me/totp/disable", map[string]string{"password": "password123"}, []*http.Cookie{loginCookie})
	if res.StatusCode != 200 {
		t.Fatalf("disable status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Login no longer asks for TOTP.
	res = post("/api/v1/login", creds, nil)
	if res.StatusCode != 200 {
		t.Fatalf("login after disable status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var direct struct {
		User         map[string]any `json:"user"`
		TOTPRequired bool           `json:"totp_required"`
	}
	decode(res, &direct)
	if direct.TOTPRequired || direct.User["username"] != "admin" {
		t.Fatalf("unexpected login after disable: %+v", direct)
	}
}

func TestTOTPConcurrentChallengeAndRecoveryAreSingleUse(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	codes, hashes, err := otp.GenerateRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetUserTOTPSecret(admin.ID, secret); err != nil {
		t.Fatal(err)
	}
	if err := env.store.EnableUserTOTP(admin.ID, hashes, 0); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	concurrentLogin := func(challenges []string, code string) (statuses []int, sessionCookies int) {
		t.Helper()
		start := make(chan struct{})
		var wg sync.WaitGroup
		results := make([]*http.Response, len(challenges))
		bodies := make([][]byte, len(challenges))
		for i, ch := range challenges {
			bodies[i] = jsonBody(t, map[string]string{"challenge": ch, "code": code})
		}
		for i := range challenges {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				results[i] = env.request(http.MethodPost, "localhost", "/api/v1/login/totp", bodies[i], nil, headers)
			}(i)
		}
		close(start)
		wg.Wait()
		for _, res := range results {
			statuses = append(statuses, res.StatusCode)
			if findCookie(res.Cookies(), sessionCookie) != nil {
				sessionCookies++
			}
			res.Body.Close()
		}
		return statuses, sessionCookies
	}

	// One recovery code cannot be consumed twice across two concurrent challenges.
	recoveryChallenges := []string{"recovery-a", "recovery-b"}
	for _, ch := range recoveryChallenges {
		if err := env.store.CreateLoginChallenge(sha256hex(ch), admin.ID, 5*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	statuses, sessions := concurrentLogin(recoveryChallenges, strings.ToLower(codes[0]))
	if sessions != 1 {
		t.Fatalf("concurrent recovery statuses=%v sessions=%d, want 1", statuses, sessions)
	}
	okCount := 0
	for _, s := range statuses {
		if s == http.StatusOK {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent recovery statuses=%v, want exactly one 200", statuses)
	}
	totpState, err := env.store.GetUserTOTP(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(strings.Split(totpState.Recovery, ",")); got != len(codes)-1 {
		t.Fatalf("recovery hashes remaining=%d, want %d", got, len(codes)-1)
	}

	// The same challenge cannot be completed twice concurrently.
	if err := env.store.CreateLoginChallenge(sha256hex("totp-shared"), admin.ID, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	code, err := otp.CodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	statuses, sessions = concurrentLogin([]string{"totp-shared", "totp-shared"}, code)
	if sessions != 1 {
		t.Fatalf("concurrent challenge statuses=%v sessions=%d, want 1", statuses, sessions)
	}
	okCount = 0
	for _, s := range statuses {
		if s == http.StatusOK {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent challenge statuses=%v, want exactly one 200", statuses)
	}
	// The challenge row is consumed.
	if _, err := env.store.GetLoginChallenge(sha256hex("totp-shared")); err != errNotFound {
		t.Fatalf("challenge after concurrent login err=%v, want errNotFound", err)
	}
}

func TestTOTPCounterReplayProtection(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	if err := env.store.SetUserTOTPSecret(admin.ID, secret); err != nil {
		t.Fatal(err)
	}
	counter, ok := otp.VerifyCounter(secret, "287082", time.Unix(59, 0))
	if !ok || counter != 1 {
		t.Fatalf("verifyTOTPCounter = %d, %v", counter, ok)
	}
	if err := env.store.EnableUserTOTP(admin.ID, "", counter); err != nil {
		t.Fatal(err)
	}
	if consumed, err := env.store.ConsumeUserTOTPCounter(admin.ID, counter); err != nil || consumed {
		t.Fatalf("enrollment counter replay consumed=%v err=%v", consumed, err)
	}
	if consumed, err := env.store.ConsumeUserTOTPCounter(admin.ID, counter+1); err != nil || !consumed {
		t.Fatalf("newer counter consumed=%v err=%v", consumed, err)
	}
	if consumed, err := env.store.ConsumeUserTOTPCounter(admin.ID, counter); err != nil || consumed {
		t.Fatalf("older counter replay consumed=%v err=%v", consumed, err)
	}
}

func TestTOTPLockoutAcrossIPs(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.LoginMaxFails = 2
	env.app.cfg.LoginLockMinutes = 5
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetUserTOTPSecret(admin.ID, "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.EnableUserTOTP(admin.ID, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateLoginChallenge(sha256hex("lockout-challenge"), admin.ID, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	totpPost := func(remote, code string) int {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/login/totp",
			bytes.NewReader(jsonBody(t, map[string]string{"challenge": "lockout-challenge", "code": code})))
		req.Host = "localhost"
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost")
		rec := httptest.NewRecorder()
		env.app.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < 2; i++ {
		if code := totpPost("192.0.2.10:4444", "000000"); code != 401 {
			t.Fatalf("wrong TOTP %d status=%d, want 401", i, code)
		}
	}
	// The account bucket is shared across IPs, so another IP cannot continue guessing.
	valid, err := otp.CodeAt("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code := totpPost("198.51.100.20:5555", valid); code != 429 {
		t.Fatalf("TOTP from another IP after lock status=%d, want 429", code)
	}
	// Password login for the locked account is also blocked from a fresh IP.
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/login",
		bytes.NewReader(jsonBody(t, map[string]string{"username": "admin", "password": "password123"})))
	req.Host = "localhost"
	req.RemoteAddr = "203.0.113.30:6666"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost")
	rec := httptest.NewRecorder()
	env.app.ServeHTTP(rec, req)
	if rec.Code != 429 {
		t.Fatalf("password login on locked account status=%d, want 429", rec.Code)
	}
}

func TestTOTPPasswordLoginDoesNotResetFailureCounter(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.LoginMaxFails = 2
	env.app.cfg.LoginLockMinutes = 5
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	if err := env.store.SetUserTOTPSecret(admin.ID, secret); err != nil {
		t.Fatal(err)
	}
	if err := env.store.EnableUserTOTP(admin.ID, "", 0); err != nil {
		t.Fatal(err)
	}
	postJSON := func(remote string, path string, body map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://localhost"+path, bytes.NewReader(jsonBody(t, body)))
		req.Host = "localhost"
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost")
		rec := httptest.NewRecorder()
		env.app.ServeHTTP(rec, req)
		return rec
	}
	// One wrong TOTP code, then a valid password that reaches the TOTP step.
	if rec := postJSON("192.0.2.10:4444", "/api/v1/login/totp", map[string]string{"challenge": "missing", "code": "000000"}); rec.Code != 401 {
		t.Fatalf("missing challenge status=%d", rec.Code)
	}
	if err := env.store.CreateLoginChallenge(sha256hex("throttle-challenge"), admin.ID, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if rec := postJSON("192.0.2.10:4444", "/api/v1/login/totp", map[string]string{"challenge": "throttle-challenge", "code": "000000"}); rec.Code != 401 {
		t.Fatalf("wrong totp status=%d", rec.Code)
	}
	loginRec := postJSON("192.0.2.10:4444", "/api/v1/login", map[string]string{"username": "admin", "password": "password123"})
	if loginRec.Code != 200 || !strings.Contains(loginRec.Body.String(), "totp_required") {
		t.Fatalf("password step status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	// The failed TOTP count must still be active, so the next wrong code locks the account.
	if rec := postJSON("192.0.2.10:4444", "/api/v1/login/totp", map[string]string{"challenge": "throttle-challenge", "code": "000000"}); rec.Code != 401 {
		t.Fatalf("second wrong totp status=%d", rec.Code)
	}
	valid, err := otp.CodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rec := postJSON("198.51.100.20:5555", "/api/v1/login/totp", map[string]string{"challenge": "throttle-challenge", "code": valid}); rec.Code != 429 {
		t.Fatalf("locked totp status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminResetTOTPAndChallengeCleanup(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	hash, err := hashPassword("userpass")
	if err != nil {
		t.Fatal(err)
	}
	u, err := env.store.CreateUser("totpuser", hash, "user")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := otp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetUserTOTPSecret(u.ID, secret); err != nil {
		t.Fatal(err)
	}
	_, hashes, err := otp.GenerateRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.EnableUserTOTP(u.ID, hashes, 0); err != nil {
		t.Fatal(err)
	}

	// Admin cannot bypass their own 2FA through the admin API.
	res := env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/1", jsonBody(t, map[string]any{"reset_totp": true}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 400 {
		t.Fatalf("self reset_totp status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Admin can reset another user's 2FA.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+jsonNumber(u.ID), jsonBody(t, map[string]any{"reset_totp": true}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("reset_totp status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		User User `json:"user"`
	}
	if err := json.NewDecoder(res.Body).Decode(&patched); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if patched.User.TOTPEnabled {
		t.Fatal("reset_totp left totp_enabled true")
	}
	totp, err := env.store.GetUserTOTP(u.ID)
	if err != nil || totp.Enabled || totp.Secret != "" || totp.Recovery != "" {
		t.Fatalf("TOTP state after admin reset: %+v err=%v", totp, err)
	}
	logs, err := env.store.ListAudit(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range logs {
		if l.Action == "user_update" && strings.Contains(l.Detail, "重置两步验证") {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit log missing reset_totp entry: %+v", logs)
	}

	// Expired challenges are rejected and cleaned up.
	tokenHash := sha256hex("expired-token")
	if err := env.store.CreateLoginChallenge(tokenHash, 1, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.GetLoginChallenge(tokenHash); err != errNotFound {
		t.Fatalf("expired challenge err=%v, want errNotFound", err)
	}
	if err := env.store.CreateLoginChallenge(tokenHash, 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	uid, err := env.store.GetLoginChallenge(tokenHash)
	if err != nil || uid != 1 {
		t.Fatalf("valid challenge uid=%d err=%v", uid, err)
	}
	env.store.DeleteLoginChallengesByUser(1)
	if _, err := env.store.GetLoginChallenge(tokenHash); err != errNotFound {
		t.Fatalf("challenge after user cleanup err=%v, want errNotFound", err)
	}
	// Direct expired row is removed by CleanupExpired.
	if _, err := env.store.db.Exec(`INSERT INTO login_challenges(token_hash,user_id,expires_at,created_at) VALUES(?,?,?,?)`, "direct", 1, now()-10, now()); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CleanupExpired(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := env.store.db.QueryRow(`SELECT COUNT(*) FROM login_challenges WHERE token_hash='direct'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("CleanupExpired did not remove expired login challenge")
	}
}
