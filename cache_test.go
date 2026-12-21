package main

import (
	"errors"
	"testing"
	"time"
)

func TestGameCacheInvalidatesOnUpdates(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	g, err := st.CreateGame(Game{Key: "cachegame", Name: "Cache Game", Engine: "mv", RootPath: "/tmp/cache-game", WebRoot: "/tmp/cache-game/www", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetGameByKey("cachegame")
	if err != nil || got.ID != g.ID {
		t.Fatalf("GetGameByKey after create = %+v, %v", got, err)
	}
	if _, err := st.GetGame(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetGameByRoot(g.RootPath); err != nil {
		t.Fatal(err)
	}

	if err := st.UpdateGameFields(g.ID, "Renamed", "desc", "tag", false); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetGameByKey("cachegame")
	if err != nil || got.Name != "Renamed" || got.Enabled {
		t.Fatalf("cached game was not invalidated after update: %+v, %v", got, err)
	}
	got, err = st.GetGame(g.ID)
	if err != nil || got.Name != "Renamed" {
		t.Fatalf("cached game by id was not invalidated after update: %+v, %v", got, err)
	}

	if err := st.UpdateGameWebRootMeta(g.ID, "/tmp/cache-game/www2", "{}"); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetGameByKey("cachegame")
	if err != nil || got.WebRoot != "/tmp/cache-game/www2" {
		t.Fatalf("cached game was not invalidated after web root update: %+v, %v", got, err)
	}

	if err := st.DeleteGame(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetGameByKey("cachegame"); !errors.Is(err, errNotFound) {
		t.Fatalf("deleted game still served from cache: %v", err)
	}
}

func TestRuntimeSessionCacheInvalidation(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	u, err := st.CreateUser("cacheuser", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGame(Game{Key: "cachegame", Name: "Cache Game", Engine: "mv", RootPath: "/tmp/cache-game", WebRoot: "/tmp/cache-game/www", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateRuntimeSession("tok1", u.ID, g.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		got, err := st.GetRuntimeSession("tok1", g.ID, time.Hour, false)
		if err != nil || got.ID != u.ID {
			t.Fatalf("GetRuntimeSession #%d = %+v, %v", i, got, err)
		}
	}

	// Disabling a user must reject a cached runtime session immediately.
	if err := st.UpdateUser(u.ID, "user", true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetRuntimeSession("tok1", g.ID, time.Hour, false); !errors.Is(err, errNotFound) {
		t.Fatalf("disabled user's cached session still valid: %v", err)
	}
	if err := st.UpdateUser(u.ID, "user", false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetRuntimeSession("tok1", g.ID, time.Hour, false); err != nil {
		t.Fatalf("re-enabled user's session invalid: %v", err)
	}

	// Revoking runtime sessions must drop cached entries too.
	st.DeleteRuntimeSessionsByUser(u.ID)
	if _, err := st.GetRuntimeSession("tok1", g.ID, time.Hour, false); !errors.Is(err, errNotFound) {
		t.Fatalf("revoked cached session still valid: %v", err)
	}

	// New sessions are picked up and touch refreshes the cached expiry.
	if err := st.CreateRuntimeSession("tok2", u.ID, g.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetRuntimeSession("tok2", g.ID, time.Hour, true); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetRuntimeSession("tok2", g.ID, time.Hour, false); err != nil || got.ID != u.ID {
		t.Fatalf("touched session lookup = %+v, %v", got, err)
	}
}
