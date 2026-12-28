package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"rpgmaker-online/internal/savemeta"
)

func TestSaveInspectAndLightEdit(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	// Create a real MV (LZString base64) save through the runtime API.
	doc := `{"system":{"_framesOnSave":120},"party":{"_gold":500,"_steps":10},"actors":{"@":"Game_Actors","_data":[null,{"_name":"Alice"}]}}`
	encoded, err := savemeta.EncodeSaveJSON("mv", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	// Saves are normally written via runtime API; write directly to the store.
	u, _ := env.store.GetUserByUsername("admin")
	if _, err := env.store.ManagerPutSave(u.ID, env.game.ID, "file1.rpgsave", encoded, sha256bytes(encoded), "game", 5); err != nil {
		t.Fatal(err)
	}
	// Find the save ID and current version.
	saves, err := env.store.ListSaveMetas(u.ID, env.game.ID)
	if err != nil || len(saves) != 1 {
		t.Fatalf("saves=%v err=%v", saves, err)
	}
	saveID := jsonNumber(saves[0].ID)
	base := "/api/v1/games/" + jsonNumber(env.game.ID) + "/saves/" + saveID

	// Inspect returns decoded JSON document.
	res := env.request(http.MethodGet, "localhost", base+"/inspect", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("inspect status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var ins SaveInspectResponse
	if err := json.NewDecoder(res.Body).Decode(&ins); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if ins.Format != "json" || !ins.Editable || ins.Document == nil {
		t.Fatalf("unexpected inspect: %+v", ins)
	}

	// Edit party._gold = 999.
	res = env.request(http.MethodPost, "localhost", base+"/edit",
		jsonBody(t, map[string]any{"path": "party._gold", "value": 999, "version": saves[0].Version}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("edit status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	stored, err := env.store.GetSaveFileByName(u.ID, env.game.ID, "file1.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := savemeta.DecodeSaveJSON("mv", stored.Data)
	if err != nil {
		t.Fatal(err)
	}
	var edited struct {
		System struct {
			Frames int `json:"_framesOnSave"`
		} `json:"system"`
		Party struct {
			Gold int `json:"_gold"`
		} `json:"party"`
	}
	if err := json.Unmarshal(raw, &edited); err != nil {
		t.Fatal(err)
	}
	if edited.Party.Gold != 999 || edited.System.Frames != 120 {
		t.Fatalf("edited save = %s", raw)
	}

	// Type mismatch, missing path, object path, stale version and bad format fail.
	current, _ := env.store.GetSaveFileByName(u.ID, env.game.ID, "file1.rpgsave")
	curVer := current.Version
	badCases := []struct {
		path   string
		body   map[string]any
		status int
	}{
		{"party._gold", map[string]any{"path": "party._gold", "value": "x", "version": curVer}, 400},
		{"missing", map[string]any{"path": "party.nope", "value": 1, "version": curVer}, 400},
		{"party", map[string]any{"path": "party", "value": 1, "version": curVer}, 400},
		{"stale", map[string]any{"path": "party._gold", "value": 1, "version": curVer - 1}, 409},
		{"empty path", map[string]any{"path": "", "value": 1, "version": curVer}, 400},
	}
	for _, tc := range badCases {
		res = env.request(http.MethodPost, "localhost", base+"/edit", jsonBody(t, tc.body), []*http.Cookie{env.cookie}, hdr)
		if res.StatusCode != tc.status {
			t.Fatalf("%s: status=%d body=%s", tc.path, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}

	// Array index edit uses updated version.
	current, _ = env.store.GetSaveFileByName(u.ID, env.game.ID, "file1.rpgsave")
	res = env.request(http.MethodPost, "localhost", base+"/edit",
		jsonBody(t, map[string]any{"path": "actors._data.1._name", "value": "Bob", "version": current.Version}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("array edit status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Non-editable binary save reports binary format.
	bin := []byte{0, 1, 2, 3, 255}
	if _, err := env.store.ManagerPutSave(u.ID, env.game.ID, "custom.bin", bin, sha256bytes(bin), "game", 5); err != nil {
		t.Fatal(err)
	}
	saves, _ = env.store.ListSaveMetas(u.ID, env.game.ID)
	var binMeta SaveMeta
	for _, s := range saves {
		if s.Name == "custom.bin" {
			binMeta = s
		}
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/saves/"+jsonNumber(binMeta.ID)+"/inspect", nil, []*http.Cookie{env.cookie}, nil)
	var bins SaveInspectResponse
	_ = json.NewDecoder(res.Body).Decode(&bins)
	res.Body.Close()
	if bins.Format != "binary" || bins.Editable || !strings.Contains(bins.HexPreview, "00 01 02") {
		t.Fatalf("binary inspect = %+v", bins)
	}
}
