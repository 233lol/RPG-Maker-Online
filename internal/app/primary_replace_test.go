package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrimaryReplaceAllocatesFreshTargetAndPreservesOldPack(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	root := t.TempDir()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "primary", "kind": "local", "enabled": true, "root_path": root}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("set primary status=%d", res.StatusCode)
	}
	ps, err := env.app.resolvePrimaryStorage()
	if err != nil {
		t.Fatal(err)
	}
	oldRel := "packgame.rmopk"
	oldPath := filepath.Join(root, oldRel)
	if err := os.WriteFile(oldPath, []byte("OLD-PACK"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := Game{Key: "packgame", StorageKind: storageKindPack(), RootPath: oldPath, BackendID: backend.ID}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	target, err := env.app.chooseReplaceTargetRel(ctx, ps, g, oldRel)
	if err != nil {
		t.Fatal(err)
	}
	if target == oldRel {
		t.Fatalf("chooseReplaceTargetRel reused existing pack %q", oldRel)
	}
	newPack := filepath.Join(t.TempDir(), "new.rmopk")
	if err := os.WriteFile(newPack, []byte("NEW-PACK"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := env.app.deliverReplacePack(ctx, ps, newPack, target); err != nil {
		t.Fatal(err)
	}
	gotOld, err := os.ReadFile(oldPath)
	if err != nil || string(gotOld) != "OLD-PACK" {
		t.Fatalf("old pack after deliver = %q, %v; want intact OLD-PACK", gotOld, err)
	}
	absNew, err := ps.localAbs(target)
	if err != nil {
		t.Fatal(err)
	}
	gotNew, err := os.ReadFile(absNew)
	if err != nil || string(gotNew) != "NEW-PACK" {
		t.Fatalf("new pack = %q, %v; want NEW-PACK", gotNew, err)
	}
}
