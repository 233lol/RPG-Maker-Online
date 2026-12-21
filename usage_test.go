package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestStorageUsageLifecycleAndEndpoints(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	gameID := env.game.ID

	for _, body := range []string{"aaaa", "bbbbbb"} {
		if _, err := env.store.ManagerPutSave(admin.ID, gameID, "file1.rpgsave", []byte(body), sha256bytes([]byte(body)), "game", 3); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.store.CreateSnapshot(admin.ID, gameID, "snap", "", 5); err != nil {
		t.Fatal(err)
	}
	val := "abc"
	if _, err := env.store.ApplyStorageChanges(admin.ID, gameID, []StorageChange{{Key: "ls:key", Value: &val, BaseVersion: 0}}); err != nil {
		t.Fatal(err)
	}

	usage, err := env.store.UserStorageUsage(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usage.SaveCount != 1 || usage.SaveBytes != 6 ||
		usage.RevisionCount != 2 || usage.RevisionBytes != 10 ||
		usage.SnapshotCount != 1 || usage.SnapshotBytes != 6 ||
		usage.PluginCount != 1 || usage.PluginBytes != 3 ||
		usage.TotalBytes != 25 {
		t.Fatalf("unexpected lifecycle usage: %+v", usage)
	}

	res := env.request(http.MethodGet, "localhost", "/api/v1/me/storage", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("me storage status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var meResp struct {
		Storage    StorageUsage `json:"storage"`
		QuotaBytes int64        `json:"quota_bytes"`
	}
	if err := json.NewDecoder(res.Body).Decode(&meResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if meResp.Storage != usage {
		t.Fatalf("me storage = %+v, want %+v", meResp.Storage, usage)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin users status=%d", res.StatusCode)
	}
	var users struct {
		Users []AdminUserView `json:"users"`
	}
	if err := json.NewDecoder(res.Body).Decode(&users); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(users.Users) != 1 || users.Users[0].StorageUsage != usage {
		t.Fatalf("admin users usage = %+v, want %+v", users.Users, usage)
	}

	// Deleting the active file releases active bytes but preserves history and snapshot stats.
	if _, err := env.store.DeleteSaveFile(admin.ID, gameID, "file1.rpgsave", 2); err != nil {
		t.Fatal(err)
	}
	usage2, err := env.store.UserStorageUsage(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usage2.SaveCount != 0 || usage2.SaveBytes != 0 || usage2.RevisionCount != 2 || usage2.SnapshotCount != 1 || usage2.TotalBytes != 19 {
		t.Fatalf("unexpected usage after delete: %+v", usage2)
	}
}
