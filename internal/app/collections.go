package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	collectionNameMaxRunes = 100
	collectionDescMaxRunes = 1000
	collectionMaxPerUser   = 50
	collectionMaxItems     = 500
)

type CollectionGame struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Engine          string `json:"engine"`
	HasIcon         bool   `json:"has_icon"`
	Enabled         bool   `json:"enabled"`
	Favorite        bool   `json:"favorite"`
	Status          string `json:"status"`
	PlaytimeSeconds int64  `json:"playtime_seconds"`
}

type GameCollection struct {
	ID          int64            `json:"id"`
	UserID      int64            `json:"user_id"`
	Username    string           `json:"username,omitempty"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	IsPublic    bool             `json:"is_public"`
	CreatedAt   int64            `json:"created_at"`
	UpdatedAt   int64            `json:"updated_at"`
	GameIDs     []int64          `json:"game_ids"`
	Games       []CollectionGame `json:"games"`
}

type GameCollectionBrief struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IsPublic bool   `json:"is_public"`
	HasGame  bool   `json:"has_game"`
}

func collectionValidation(name, desc string) (string, string, string) {
	name = strings.TrimSpace(name)
	desc = strings.TrimSpace(desc)
	if name == "" {
		return "", "", "清单名称不能为空"
	}
	if utf8.RuneCountInString(name) > collectionNameMaxRunes {
		return "", "", "清单名称不能超过 100 个字符"
	}
	if utf8.RuneCountInString(desc) > collectionDescMaxRunes {
		return "", "", "清单说明不能超过 1000 个字符"
	}
	return name, desc, ""
}

func (s *Store) collectionGames(collectionID, viewerID int64) ([]int64, []CollectionGame, error) {
	rows, err := s.rdb().Query(`SELECT g.id,g.name,g.engine,g.enabled,COALESCE(ug.status,''),COALESCE(ug.favorite,0),COALESCE(ug.playtime_seconds,0),
		CASE WHEN g.icon_path<>'' OR c.game_id IS NOT NULL THEN 1 ELSE 0 END
		FROM game_collection_items ci
		JOIN games g ON g.id=ci.game_id
		LEFT JOIN user_games ug ON ug.user_id=? AND ug.game_id=g.id
		LEFT JOIN game_covers c ON c.game_id=g.id
		WHERE ci.collection_id=? AND g.deleted_at=0
		ORDER BY ci.added_at DESC, g.id DESC`, viewerID, collectionID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ids := []int64{}
	games := []CollectionGame{}
	for rows.Next() {
		var g CollectionGame
		var enabled, fav, hasIcon int
		if err := rows.Scan(&g.ID, &g.Name, &g.Engine, &enabled, &g.Status, &fav, &g.PlaytimeSeconds, &hasIcon); err != nil {
			return nil, nil, err
		}
		g.Enabled = enabled != 0
		g.Favorite = fav != 0
		g.HasIcon = hasIcon != 0
		ids = append(ids, g.ID)
		games = append(games, g)
	}
	return ids, games, rows.Err()
}

func (s *Store) GetGameCollection(id int64) (GameCollection, error) {
	var c GameCollection
	var public int
	err := s.rdb().QueryRow(`SELECT c.id,c.user_id,COALESCE(u.username,''),c.name,c.description,c.is_public,c.created_at,c.updated_at
		FROM game_collections c LEFT JOIN users u ON u.id=c.user_id WHERE c.id=?`, id).
		Scan(&c.ID, &c.UserID, &c.Username, &c.Name, &c.Description, &public, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil {
		return c, err
	}
	c.IsPublic = public != 0
	return c, nil
}

func (s *Store) ListUserCollections(userID int64) ([]GameCollection, error) {
	rows, err := s.rdb().Query(`SELECT id,user_id,name,description,is_public,created_at,updated_at
		FROM game_collections WHERE user_id=? ORDER BY updated_at DESC, id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameCollection{}
	for rows.Next() {
		var c GameCollection
		var public int
		if err := rows.Scan(&c.ID, &c.UserID, &c.Name, &c.Description, &public, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.IsPublic = public != 0
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		ids, games, err := s.collectionGames(out[i].ID, userID)
		if err != nil {
			return nil, err
		}
		out[i].GameIDs = ids
		out[i].Games = games
	}
	return out, nil
}

// ListPublicCollections returns public collections across users, newest first.
func (s *Store) ListPublicCollections(limit int) ([]GameCollection, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	rows, err := s.rdb().Query(`SELECT c.id,c.user_id,COALESCE(u.username,''),c.name,c.description,c.is_public,c.created_at,c.updated_at
		FROM game_collections c LEFT JOIN users u ON u.id=c.user_id
		WHERE c.is_public=1 AND u.disabled=0
		ORDER BY c.updated_at DESC, c.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameCollection{}
	for rows.Next() {
		var c GameCollection
		var public int
		if err := rows.Scan(&c.ID, &c.UserID, &c.Username, &c.Name, &c.Description, &public, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.IsPublic = public != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// UserCollectionBriefs returns the caller's collections annotated with whether
// each contains gameID (used by the game detail response).
func (s *Store) UserCollectionBriefs(userID, gameID int64) ([]GameCollectionBrief, error) {
	rows, err := s.rdb().Query(`SELECT c.id,c.name,c.is_public,
		EXISTS(SELECT 1 FROM game_collection_items ci WHERE ci.collection_id=c.id AND ci.game_id=?)
		FROM game_collections c WHERE c.user_id=? ORDER BY c.updated_at DESC, c.id DESC`, gameID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameCollectionBrief{}
	for rows.Next() {
		var b GameCollectionBrief
		var public, has int
		if err := rows.Scan(&b.ID, &b.Name, &public, &has); err != nil {
			return nil, err
		}
		b.IsPublic = public != 0
		b.HasGame = has != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) CreateGameCollection(userID int64, name, desc string, isPublic bool) (GameCollection, error) {
	ts := now()
	c := GameCollection{UserID: userID, Name: name, Description: desc, IsPublic: isPublic, CreatedAt: ts, UpdatedAt: ts}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM game_collections WHERE user_id=?`, userID).Scan(&count); err != nil {
			return err
		}
		if count >= collectionMaxPerUser {
			return errCollectionLimit
		}
		return tx.QueryRow(`INSERT INTO game_collections(user_id,name,description,is_public,created_at,updated_at)
			VALUES(?,?,?,?,?,?) RETURNING id`, userID, name, desc, boolInt(isPublic), ts, ts).Scan(&c.ID)
	})
	if err != nil {
		return c, err
	}
	c.GameIDs = []int64{}
	c.Games = []CollectionGame{}
	return c, nil
}

var errCollectionLimit = errors.New("collection limit exceeded")

func (s *Store) UpdateGameCollection(userID, id int64, name, desc string, isPublic bool) error {
	res, err := s.db.Exec(`UPDATE game_collections SET name=?, description=?, is_public=?, updated_at=?
		WHERE id=? AND user_id=?`, name, desc, boolInt(isPublic), now(), id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Store) DeleteGameCollection(userID, id int64) error {
	res, err := s.db.Exec(`DELETE FROM game_collections WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Store) AddGameToCollection(userID, collectionID, gameID int64) error {
	return s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		c, err := s.GetGameCollection(collectionID)
		if err != nil {
			return err
		}
		if c.UserID != userID {
			return errNotFound
		}
		var exists int
		if err := tx.QueryRow(`SELECT 1 FROM game_collection_items WHERE collection_id=? AND game_id=?`, collectionID, gameID).Scan(&exists); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM game_collection_items WHERE collection_id=?`, collectionID).Scan(&count); err != nil {
			return err
		}
		if count >= collectionMaxItems {
			return errCollectionLimit
		}
		ts := now()
		if _, err := tx.Exec(`INSERT INTO game_collection_items(collection_id,game_id,added_at) VALUES(?,?,?)`, collectionID, gameID, ts); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE game_collections SET updated_at=? WHERE id=?`, ts, collectionID)
		return err
	})
}

func (s *Store) RemoveGameFromCollection(userID, collectionID, gameID int64) error {
	c, err := s.GetGameCollection(collectionID)
	if err != nil {
		return err
	}
	if c.UserID != userID {
		return errNotFound
	}
	if _, err := s.db.Exec(`DELETE FROM game_collection_items WHERE collection_id=? AND game_id=?`, collectionID, gameID); err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE game_collections SET updated_at=? WHERE id=?`, now(), collectionID)
	return err
}

func (a *App) filterCollectionForViewer(c *GameCollection, viewer User) {
	ids := make([]int64, 0, len(c.Games))
	games := make([]CollectionGame, 0, len(c.Games))
	for _, g := range c.Games {
		if !a.userCanSeeGame(viewer, g.ID) {
			continue
		}
		ids = append(ids, g.ID)
		games = append(games, g)
	}
	c.GameIDs = ids
	c.Games = games
}

func (a *App) handleCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/collections"), "/")
	parts := []string{}
	if rest != "" {
		parts = strings.Split(rest, "/")
	}
	switch {
	case len(parts) == 0:
		switch r.Method {
		case http.MethodGet:
			cols, err := a.store.ListUserCollections(u.ID)
			if err != nil {
				writeError(w, 500, "读取游戏清单失败")
				return
			}
			for i := range cols {
				a.filterCollectionForViewer(&cols[i], u)
			}
			writeJSON(w, 200, map[string]any{"collections": cols})
		case http.MethodPost:
			if !a.mutationAllowed(w, r) {
				return
			}
			var req struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				IsPublic    bool   `json:"is_public"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			name, desc, msg := collectionValidation(req.Name, req.Description)
			if msg != "" {
				writeError(w, 400, msg)
				return
			}
			c, err := a.store.CreateGameCollection(u.ID, name, desc, req.IsPublic)
			if err != nil {
				if errors.Is(err, errCollectionLimit) {
					writeError(w, 400, "游戏清单数量已达上限")
					return
				}
				if isUniqueConstraintError(err) {
					writeError(w, 409, "已存在同名游戏清单")
					return
				}
				writeError(w, 500, "创建游戏清单失败")
				return
			}
			writeJSON(w, 201, map[string]any{"collection": c})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	case len(parts) == 1 && parts[0] == "public":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		cols, err := a.store.ListPublicCollections(100)
		if err != nil {
			writeError(w, 500, "读取公开游戏清单失败")
			return
		}
		for i := range cols {
			ids, games, err := a.store.collectionGames(cols[i].ID, u.ID)
			if err != nil {
				continue
			}
			cols[i].GameIDs, cols[i].Games = ids, games
			a.filterCollectionForViewer(&cols[i], u)
		}
		writeJSON(w, 200, map[string]any{"collections": cols})
		return
	case len(parts) == 1:
		id, ok := parseID(parts[0])
		if !ok {
			writeError(w, 400, "无效的清单 ID")
			return
		}
		c, err := a.store.GetGameCollection(id)
		if err != nil {
			writeError(w, 404, "游戏清单不存在")
			return
		}
		switch r.Method {
		case http.MethodGet:
			if c.UserID != u.ID && !c.IsPublic {
				writeError(w, 404, "游戏清单不存在")
				return
			}
			ids, games, err := a.store.collectionGames(c.ID, u.ID)
			if err != nil {
				writeError(w, 500, "读取游戏清单失败")
				return
			}
			c.GameIDs, c.Games = ids, games
			a.filterCollectionForViewer(&c, u)
			writeJSON(w, 200, map[string]any{"collection": c})
		case http.MethodPatch, http.MethodPut:
			if !a.mutationAllowed(w, r) {
				return
			}
			if c.UserID != u.ID {
				writeError(w, 404, "游戏清单不存在")
				return
			}
			var req struct {
				Name        *string `json:"name"`
				Description *string `json:"description"`
				IsPublic    *bool   `json:"is_public"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			name, desc, isPublic := c.Name, c.Description, c.IsPublic
			if req.Name != nil {
				name = *req.Name
			}
			if req.Description != nil {
				desc = *req.Description
			}
			if req.IsPublic != nil {
				isPublic = *req.IsPublic
			}
			name, desc, msg := collectionValidation(name, desc)
			if msg != "" {
				writeError(w, 400, msg)
				return
			}
			if err := a.store.UpdateGameCollection(u.ID, c.ID, name, desc, isPublic); err != nil {
				if isUniqueConstraintError(err) {
					writeError(w, 409, "已存在同名游戏清单")
					return
				}
				writeError(w, 500, "保存游戏清单失败")
				return
			}
			c.Name, c.Description, c.IsPublic = name, desc, isPublic
			ids, games, err := a.store.collectionGames(c.ID, u.ID)
			if err != nil {
				writeError(w, 500, "读取游戏清单失败")
				return
			}
			c.GameIDs, c.Games = ids, games
			a.filterCollectionForViewer(&c, u)
			writeJSON(w, 200, map[string]any{"collection": c})
		case http.MethodDelete:
			if !a.mutationAllowed(w, r) {
				return
			}
			if err := a.store.DeleteGameCollection(u.ID, c.ID); err != nil {
				writeError(w, 404, "游戏清单不存在")
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	case len(parts) == 3 && parts[1] == "games":
		cid, ok1 := parseID(parts[0])
		gid, ok2 := parseID(parts[2])
		if !ok1 || !ok2 {
			writeError(w, 400, "无效的 ID")
			return
		}
		c, err := a.store.GetGameCollection(cid)
		if err != nil || c.UserID != u.ID {
			writeError(w, 404, "游戏清单不存在")
			return
		}
		switch r.Method {
		case http.MethodPut, http.MethodPost:
			if !a.mutationAllowed(w, r) {
				return
			}
			if _, ok := a.gameAccess(w, r, u, gid); !ok {
				return
			}
			if err := a.store.AddGameToCollection(u.ID, cid, gid); err != nil {
				if errors.Is(err, errCollectionLimit) {
					writeError(w, 400, "游戏清单条目数量已达上限")
					return
				}
				writeError(w, 500, "加入游戏清单失败")
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		case http.MethodDelete:
			if !a.mutationAllowed(w, r) {
				return
			}
			if err := a.store.RemoveGameFromCollection(u.ID, cid, gid); err != nil {
				writeError(w, 500, "移出游戏清单失败")
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	default:
		writeError(w, 404, "not found")
	}
}
