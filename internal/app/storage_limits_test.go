package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func TestConfigurableStorageLimits(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	limits := StorageLimits{MaxValueBytes: 16, MaxTotalBytes: 24, MaxEntries: 2}
	env.store.SetStorageLimits(limits)
	if got := env.store.StorageLimits(); got != limits {
		t.Fatalf("StorageLimits() = %+v, want %+v", got, limits)
	}

	// Single value over the custom per-entry limit.
	if _, err := env.store.ApplyStorageChanges(admin.ID, env.game.ID, []StorageChange{
		{Key: "ls:big", Value: strPtr(strings.Repeat("x", 17)), BaseVersion: 0},
	}); !errors.Is(err, errStorageLimit) {
		t.Fatalf("expected per-entry limit error, got %v", err)
	}
	// Two entries of 12 bytes reach the custom 24-byte total.
	for _, key := range []string{"ls:a", "ls:b"} {
		if _, err := env.store.ApplyStorageChanges(admin.ID, env.game.ID, []StorageChange{
			{Key: key, Value: strPtr(strings.Repeat("y", 12)), BaseVersion: 0},
		}); err != nil {
			t.Fatalf("apply %s: %v", key, err)
		}
	}
	if _, err := env.store.ApplyStorageChanges(admin.ID, env.game.ID, []StorageChange{
		{Key: "ls:c", Value: strPtr("z"), BaseVersion: 0},
	}); !errors.Is(err, errStorageLimit) {
		t.Fatalf("expected entry count limit error, got %v", err)
	}
	// Even after deleting an entry to stay under count, exceeding total is rejected.
	env.store.SetStorageLimits(StorageLimits{MaxValueBytes: 16, MaxTotalBytes: 24, MaxEntries: 5})
	if _, err := env.store.ApplyStorageChanges(admin.ID, env.game.ID, []StorageChange{
		{Key: "ls:c", Value: strPtr("z"), BaseVersion: 0},
	}); !errors.Is(err, errStorageLimit) {
		t.Fatalf("expected total size limit error, got %v", err)
	}

	env.store.SetStorageLimits(StorageLimits{MaxValueBytes: 1024, MaxTotalBytes: 4096, MaxEntries: 10})
	payload, err := env.app.buildBootPayload(env.game, admin, "", "", "rev", nil, nil,
		[]StorageEntry{{Key: "ls:a", Value: "hello", Version: 1}}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(string(payload), "window.__RMO_BOOT__="), ";")
	var boot struct {
		StorageLimits *runtimeStorageLimits `json:"storageLimits"`
		StorageUsage  *runtimeStorageUsage  `json:"storageUsage"`
	}
	if err := json.Unmarshal([]byte(raw), &boot); err != nil {
		t.Fatalf("decode boot payload: %v (%s)", err, raw)
	}
	if boot.StorageLimits == nil || boot.StorageLimits.MaxEntries != 10 || boot.StorageLimits.MaxTotalBytes != 4096 || boot.StorageLimits.MaxValueBytes != 1024 {
		t.Fatalf("boot storageLimits = %+v", boot.StorageLimits)
	}
	if boot.StorageUsage == nil || boot.StorageUsage.Count != 1 || boot.StorageUsage.Bytes != 5 {
		t.Fatalf("boot storageUsage = %+v", boot.StorageUsage)
	}
}

func TestRuntimeStorageAcceptsBatchesOverOneMiB(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookies := []*http.Cookie{rt}
	changes := make([]map[string]any, 0, 7)
	value := strings.Repeat("x", 200<<10)
	for i := 0; i < 7; i++ {
		changes = append(changes, map[string]any{"key": "ls:big" + string(rune('a'+i)), "value": value, "base_version": 0})
	}
	res := env.request(http.MethodPost, host, "/_rmo/api/storage", jsonBody(t, map[string]any{"changes": changes}), cookies,
		map[string]string{"Content-Type": "application/json", "Origin": "http://" + host})
	if res.StatusCode != 200 {
		t.Fatalf("large storage batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/api/storage", nil, cookies, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list storage status=%d", res.StatusCode)
	}
	defer res.Body.Close()
}

func TestStorageLimitErrorLocalization(t *testing.T) {
	msg := storageLimitError(StorageLimits{MaxEntries: 500, MaxTotalBytes: 4 << 20, MaxValueBytes: 256 << 10})
	if msg != "插件存储超出容量限制（最多 500 条 / 4 MB，单条 256 KB）" {
		t.Fatalf("default limit message = %q", msg)
	}
	if _, en := localizeError(msg); en == "" {
		t.Fatalf("default storage limit message has no English translation")
	}
	custom := storageLimitError(StorageLimits{MaxEntries: 20, MaxTotalBytes: 8 << 20, MaxValueBytes: 512 << 10})
	if custom != "插件存储超出容量限制（最多 20 条 / 8 MB，单条 512 KB）" {
		t.Fatalf("custom limit message = %q", custom)
	}
	_, en := localizeError(custom)
	if !strings.HasPrefix(en, "Plugin storage limit exceeded (") {
		t.Fatalf("custom limit translation = %q", en)
	}
}
