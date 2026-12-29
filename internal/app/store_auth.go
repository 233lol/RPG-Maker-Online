package app

import (
	"database/sql"
	"errors"
	"strconv"
	"time"
)

func (s *Store) CreateSession(tokenHash string, userID int64, expiresAt int64, ip, userAgent string) error {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,created_at,last_seen_at,ip,user_agent) VALUES(?,?,?,?,?,?,?)`,
		tokenHash, userID, expiresAt, ts, ts, ip, userAgent)
	return err
}

// ManagerSession is a manager login session exposed to its owner. ID is a
// one-way derived public identifier; the stored token hash is never returned.
type ManagerSession struct {
	ID         string `json:"id"`
	CreatedAt  int64  `json:"created_at"`
	ExpiresAt  int64  `json:"expires_at"`
	LastSeenAt int64  `json:"last_seen_at"`
	IP         string `json:"ip"`
	UserAgent  string `json:"user_agent"`
	Current    bool   `json:"current"`
}

func sessionPublicID(tokenHash string) string {
	return sha256hex("rmo-session:" + tokenHash)[:16]
}

func (s *Store) ListSessions(userID int64, currentTokenHash string) ([]ManagerSession, error) {
	rows, err := s.rdb().Query(`SELECT token_hash,created_at,expires_at,last_seen_at,ip,user_agent
		FROM sessions WHERE user_id=? AND expires_at>? ORDER BY created_at DESC, token_hash`, userID, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ManagerSession{}
	for rows.Next() {
		var hash string
		var m ManagerSession
		if err := rows.Scan(&hash, &m.CreatedAt, &m.ExpiresAt, &m.LastSeenAt, &m.IP, &m.UserAgent); err != nil {
			return nil, err
		}
		m.ID = sessionPublicID(hash)
		m.Current = currentTokenHash != "" && hash == currentTokenHash
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteSessionByPublicID revokes one of userID's sessions identified by the
// opaque public ID returned from ListSessions. It reports whether it existed.
func (s *Store) DeleteSessionByPublicID(userID int64, id string) (bool, error) {
	rows, err := s.db.Query(`SELECT token_hash FROM sessions WHERE user_id=?`, userID)
	if err != nil {
		return false, err
	}
	target := ""
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			rows.Close()
			return false, err
		}
		if sessionPublicID(hash) == id {
			target = hash
			break
		}
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if target == "" {
		return false, nil
	}
	res, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=? AND user_id=?`, target, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.clearManagerSessionCache()
	}
	return n > 0, nil
}

const maxManagerSessionCacheEntries = 4096

func (s *Store) clearManagerSessionCache() {
	s.managerMu.Lock()
	if s.managerCache == nil {
		s.managerCache = map[string]managerSessionCacheEntry{}
	} else {
		for k := range s.managerCache {
			delete(s.managerCache, k)
		}
	}
	s.managerCacheGen++
	s.managerMu.Unlock()
	s.managerTouchMu.Lock()
	if s.managerTouches == nil {
		s.managerTouches = map[string]int64{}
	} else {
		for k := range s.managerTouches {
			delete(s.managerTouches, k)
		}
	}
	s.managerTouchMu.Unlock()
}

func (s *Store) managerSessionCacheGet(tokenHash string) (managerSessionCacheEntry, bool) {
	s.managerMu.RLock()
	entry, ok := s.managerCache[tokenHash]
	s.managerMu.RUnlock()
	if !ok || entry.expires <= now() || entry.user.Disabled {
		return managerSessionCacheEntry{}, false
	}
	return entry, true
}

func (s *Store) putManagerSessionCacheLocked(tokenHash string, entry managerSessionCacheEntry, ts int64) {
	if s.managerCache == nil {
		s.managerCache = map[string]managerSessionCacheEntry{}
	}
	if _, exists := s.managerCache[tokenHash]; !exists && len(s.managerCache) >= maxManagerSessionCacheEntries {
		for k, v := range s.managerCache {
			if v.expires <= ts {
				delete(s.managerCache, k)
			}
		}
		for len(s.managerCache) >= maxManagerSessionCacheEntries {
			for k := range s.managerCache {
				delete(s.managerCache, k)
				break
			}
		}
	}
	s.managerCache[tokenHash] = entry
}

func (s *Store) GetSessionUser(tokenHash string) (User, error) {
	if entry, ok := s.managerSessionCacheGet(tokenHash); ok {
		return entry.user, nil
	}
	return s.managerFlight.Do(tokenHash, func() (User, error) {
		if entry, ok := s.managerSessionCacheGet(tokenHash); ok {
			return entry.user, nil
		}
		s.managerMu.RLock()
		gen := s.managerCacheGen
		s.managerMu.RUnlock()
		var u User
		var disabled, totpEnabled int
		var expires int64
		err := s.rdb().QueryRow(`SELECT u.id,u.username,u.password_hash,u.role,u.disabled,u.quota_bytes,u.totp_enabled,u.created_at,u.bio,u.avatar_updated_at,u.display_name,s.expires_at
			FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.expires_at>?`, tokenHash, now()).
			Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt, &u.Bio, &u.AvatarUpdatedAt, &u.DisplayName, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return u, errNotFound
		}
		if err != nil {
			return u, err
		}
		u.Disabled = disabled != 0
		u.TOTPEnabled = totpEnabled != 0
		if u.Disabled || expires <= now() {
			return u, errNotFound
		}
		s.managerMu.Lock()
		if s.managerCacheGen == gen {
			s.putManagerSessionCacheLocked(tokenHash, managerSessionCacheEntry{user: u, expires: expires}, now())
		}
		s.managerMu.Unlock()
		return u, nil
	})
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	if err == nil {
		s.clearManagerSessionCache()
	}
	return err
}

// DeleteOtherSessions revokes every manager session for the user except keepTokenHash.
func (s *Store) DeleteOtherSessions(userID int64, keepTokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, userID, keepTokenHash)
	if err == nil {
		s.clearManagerSessionCache()
	}
	return err
}

// DeleteSessionsByUser revokes every manager session of a user.
func (s *Store) DeleteSessionsByUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	if err == nil {
		s.clearManagerSessionCache()
	}
	return err
}

// DeleteLaunchTicketsByUser removes all pending launch tickets of a user.
func (s *Store) DeleteLaunchTicketsByUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM launch_tickets WHERE user_id=?`, userID)
	return err
}

// TouchSession refreshes a session's last-seen timestamp at most once a minute.
// The once-a-minute throttle is kept in memory so ordinary authenticated
// requests do not issue a write on the single SQLite write connection.
func (s *Store) TouchSession(tokenHash string) {
	ts := now()
	s.managerTouchMu.Lock()
	if s.managerTouches == nil {
		s.managerTouches = map[string]int64{}
	}
	if last, ok := s.managerTouches[tokenHash]; ok && ts-last < 60 {
		s.managerTouchMu.Unlock()
		return
	}
	if len(s.managerTouches) >= 8192 {
		for k, last := range s.managerTouches {
			if ts-last >= 120 {
				delete(s.managerTouches, k)
			}
		}
	}
	s.managerTouches[tokenHash] = ts
	s.managerTouchMu.Unlock()
	_, _ = s.db.Exec(`UPDATE sessions SET last_seen_at=? WHERE token_hash=? AND last_seen_at < ?`, ts, tokenHash, ts-60)
}

func (s *Store) CreateLaunchTicket(ticketHash string, userID, gameID int64, ttl time.Duration) error {
	_, err := s.db.Exec(`INSERT INTO launch_tickets(ticket_hash,user_id,game_id,expires_at) VALUES(?,?,?,?)`, ticketHash, userID, gameID, now()+int64(ttl.Seconds()))
	return err
}

// ConsumeLaunchTicket atomically validates and consumes a single-use ticket.
// The conditional UPDATE guarantees concurrent consumers see exactly one
// success without relying on a serialized write connection.
func (s *Store) ConsumeLaunchTicket(ticketHash string, gameID int64) (int64, int64, error) {
	ts := now()
	var userID int64
	err := s.db.QueryRow(`UPDATE launch_tickets SET used_at=?
		WHERE ticket_hash=? AND game_id=? AND used_at IS NULL AND expires_at>=?
		RETURNING user_id`, ts, ticketHash, gameID, ts).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		var exists int
		if qerr := s.rdb().QueryRow(`SELECT COUNT(*) FROM launch_tickets WHERE ticket_hash=?`, ticketHash).Scan(&exists); qerr == nil && exists == 0 {
			return 0, 0, errNotFound
		}
		return 0, 0, errors.New("ticket expired or invalid")
	}
	if err != nil {
		return 0, 0, err
	}
	var disabled int
	if err := s.rdb().QueryRow(`SELECT disabled FROM users WHERE id=?`, userID).Scan(&disabled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, 0, errNotFound
		}
		return 0, 0, err
	}
	if disabled != 0 {
		return 0, 0, errors.New("user disabled")
	}
	return userID, gameID, nil
}

func (s *Store) CreateRuntimeSession(tokenHash string, userID, gameID int64, ttl time.Duration) error {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO runtime_sessions(token_hash,user_id,game_id,expires_at,created_at,last_seen_at) VALUES(?,?,?,?,?,?)`,
		tokenHash, userID, gameID, ts+int64(ttl.Seconds()), ts, ts)
	if err == nil {
		s.removeCachedRuntimeSession(tokenHash, gameID)
		_, _ = s.db.Exec(`INSERT INTO user_games(user_id,game_id,last_played_at,play_count) VALUES(?,?,?,1)
			ON CONFLICT(user_id,game_id) DO UPDATE SET last_played_at=excluded.last_played_at, play_count=user_games.play_count+1`, userID, gameID, ts)
	}
	return err
}

// DeleteRuntimeSession removes one runtime session immediately (for example
// when the game's availability window closes while the player is active).
func (s *Store) DeleteRuntimeSession(tokenHash string, gameID int64) error {
	_, err := s.db.Exec(`DELETE FROM runtime_sessions WHERE token_hash=? AND game_id=?`, tokenHash, gameID)
	s.removeCachedRuntimeSession(tokenHash, gameID)
	return err
}

func (s *Store) clearRuntimeSessionCache() {
	s.runtimeMu.Lock()
	if s.runtimeCache == nil {
		s.runtimeCache = map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}
	} else {
		for k := range s.runtimeCache {
			delete(s.runtimeCache, k)
		}
	}
	s.runtimeCacheGen++
	s.runtimeMu.Unlock()
}

const maxRuntimeSessionCacheEntries = 4096

// pruneRuntimeSessionCacheLocked removes entries whose runtime session already
// expired. The caller must hold s.runtimeMu.
func (s *Store) pruneRuntimeSessionCacheLocked(ts int64) int {
	removed := 0
	for k, entry := range s.runtimeCache {
		if entry.expires < ts {
			delete(s.runtimeCache, k)
			removed++
		}
	}
	return removed
}

// pruneRuntimeSessionCache drops expired runtime-session cache entries without
// discarding still-valid sessions.
func (s *Store) pruneRuntimeSessionCache(ts int64) int {
	s.runtimeMu.Lock()
	removed := s.pruneRuntimeSessionCacheLocked(ts)
	s.runtimeMu.Unlock()
	return removed
}

// putRuntimeSessionCacheLocked stores an entry and keeps the cache bounded even
// when periodic maintenance is disabled. The caller must hold s.runtimeMu.
func (s *Store) putRuntimeSessionCacheLocked(key runtimeSessionCacheKey, entry runtimeSessionCacheEntry, ts int64) {
	if s.runtimeCache == nil {
		s.runtimeCache = map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}
	}
	if _, exists := s.runtimeCache[key]; !exists && len(s.runtimeCache) >= maxRuntimeSessionCacheEntries {
		s.pruneRuntimeSessionCacheLocked(ts)
		for len(s.runtimeCache) >= maxRuntimeSessionCacheEntries {
			for k := range s.runtimeCache {
				delete(s.runtimeCache, k)
				break
			}
		}
	}
	s.runtimeCache[key] = entry
}

func (s *Store) removeCachedRuntimeSession(tokenHash string, gameID int64) {
	s.runtimeMu.Lock()
	delete(s.runtimeCache, runtimeSessionCacheKey{tokenHash: tokenHash, gameID: gameID})
	s.runtimeCacheGen++
	s.runtimeMu.Unlock()
}

func (s *Store) runtimeSessionCacheGet(key runtimeSessionCacheKey) (runtimeSessionCacheEntry, bool) {
	s.runtimeMu.RLock()
	entry, ok := s.runtimeCache[key]
	s.runtimeMu.RUnlock()
	if !ok || entry.expires < now() || entry.user.Disabled {
		return runtimeSessionCacheEntry{}, false
	}
	return entry, true
}

func (s *Store) GetRuntimeSession(tokenHash string, gameID int64, ttl time.Duration, touch bool) (User, error) {
	key := runtimeSessionCacheKey{tokenHash: tokenHash, gameID: gameID}
	if entry, ok := s.runtimeSessionCacheGet(key); ok {
		if !touch {
			return entry.user, nil
		}
		// Slide the expiry only near the end of the current TTL so frequent API
		// calls do not issue a database UPDATE on every request.
		if entry.expires-now() > int64(ttl.Seconds())/2 {
			return entry.user, nil
		}
	}

	flightKey := tokenHash + ":" + strconv.FormatInt(gameID, 10)
	if touch {
		flightKey += ":touch"
	}
	return s.runtimeFlight.Do(flightKey, func() (User, error) {
		if entry, ok := s.runtimeSessionCacheGet(key); ok {
			if !touch || entry.expires-now() > int64(ttl.Seconds())/2 {
				return entry.user, nil
			}
		}
		s.runtimeMu.RLock()
		gen := s.runtimeCacheGen
		s.runtimeMu.RUnlock()

		var u User
		var disabled, totpEnabled int
		var expires int64
		err := s.rdb().QueryRow(`SELECT u.id,u.username,u.password_hash,u.role,u.disabled,u.quota_bytes,u.totp_enabled,u.created_at,u.bio,u.avatar_updated_at,u.display_name,rs.expires_at
		FROM runtime_sessions rs
		JOIN users u ON u.id=rs.user_id
		JOIN games g ON g.id=rs.game_id
		WHERE rs.token_hash=? AND rs.game_id=?
		  AND (g.access_mode<>'restricted' OR u.role='admin'
		       OR EXISTS(SELECT 1 FROM game_access ga WHERE ga.game_id=g.id AND ga.user_id=u.id)
		       OR EXISTS(SELECT 1 FROM game_group_access gga
		                 JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		                 WHERE gga.game_id=g.id AND ugm.user_id=u.id))`, tokenHash, gameID).
			Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt, &u.Bio, &u.AvatarUpdatedAt, &u.DisplayName, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			s.removeCachedRuntimeSession(tokenHash, gameID)
			return User{}, errNotFound
		}
		if err != nil {
			return User{}, err
		}
		if expires < now() {
			s.removeCachedRuntimeSession(tokenHash, gameID)
			_, _ = s.db.Exec(`DELETE FROM runtime_sessions WHERE token_hash=?`, tokenHash)
			return User{}, errNotFound
		}
		u.Disabled = disabled != 0
		u.TOTPEnabled = totpEnabled != 0
		if u.Disabled {
			s.removeCachedRuntimeSession(tokenHash, gameID)
			return User{}, errNotFound
		}
		if touch {
			ts := now()
			expires = ts + int64(ttl.Seconds())
			_, _ = s.db.Exec(`UPDATE runtime_sessions SET expires_at=?, last_seen_at=? WHERE token_hash=?`, expires, ts, tokenHash)
		}
		s.runtimeMu.Lock()
		if s.runtimeCacheGen == gen {
			s.putRuntimeSessionCacheLocked(key, runtimeSessionCacheEntry{user: u, expires: expires}, now())
		}
		s.runtimeMu.Unlock()
		return u, nil
	})
}

func (s *Store) DeleteRuntimeSessionsByUser(userID int64) {
	_, _ = s.db.Exec(`DELETE FROM runtime_sessions WHERE user_id=?`, userID)
	s.clearRuntimeSessionCache()
}
