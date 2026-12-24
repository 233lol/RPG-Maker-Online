package main

import (
	"testing"
)

func TestMaintenanceIndexesExist(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	want := []string{
		"idx_sessions_user",
		"idx_sessions_expires",
		"idx_runtime_sessions_user",
		"idx_runtime_sessions_expires",
		"idx_launch_tickets_expires",
		"idx_login_challenges_user",
		"idx_login_challenges_expires",
		"idx_saves_user_game_active",
		"idx_revisions_created",
		"idx_events_game_level",
		"idx_playtime_user_day",
		"idx_playtime_day",
	}
	rows, err := st.db.Query(`SELECT name FROM sqlite_master WHERE type='index'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range want {
		if !have[name] {
			t.Errorf("missing index %s", name)
		}
	}
}
