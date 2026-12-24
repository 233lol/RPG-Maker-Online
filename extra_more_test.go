package main

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

type fakePGConn struct {
	prepared []string
	execSQL  string
	querySQL string
	closed   bool
	beginErr error
}

func (c *fakePGConn) Prepare(q string) (driver.Stmt, error) {
	c.prepared = append(c.prepared, q)
	return nil, errors.New("prepare-stop")
}
func (c *fakePGConn) Close() error { c.closed = true; return nil }
func (c *fakePGConn) Begin() (driver.Tx, error) {
	if c.beginErr != nil {
		return nil, c.beginErr
	}
	return fakePGTx{}, nil
}
func (c *fakePGConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	c.prepared = append(c.prepared, q)
	return nil, errors.New("prepare-ctx-stop")
}
func (c *fakePGConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.execSQL = q
	return driver.RowsAffected(1), nil
}
func (c *fakePGConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.querySQL = q
	return nil, nil
}
func (c *fakePGConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return fakePGTx{}, nil
}
func (c *fakePGConn) CheckNamedValue(nv *driver.NamedValue) error { return nil }
func (c *fakePGConn) ResetSession(ctx context.Context) error      { return errors.New("reset") }
func (c *fakePGConn) Ping(ctx context.Context) error              { return errors.New("ping") }

type fakePGTx struct{}

func (fakePGTx) Commit() error   { return nil }
func (fakePGTx) Rollback() error { return nil }

type fakePGDriver struct {
	failOpen error
	conn     *fakePGConn
}

func (d *fakePGDriver) Open(name string) (driver.Conn, error) {
	if d.failOpen != nil {
		return nil, d.failOpen
	}
	return d.conn, nil
}
func (d *fakePGDriver) OpenConnector(name string) (driver.Connector, error) {
	if d.failOpen != nil {
		return nil, d.failOpen
	}
	return &fakePGConnector{conn: d.conn}, nil
}

type fakePGConnector struct {
	conn *fakePGConn
	err  error
}

func (c *fakePGConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.conn, nil
}
func (c *fakePGConnector) Driver() driver.Driver { return &fakePGDriver{} }

type minimalConn struct{ began, prepared bool }

func (c *minimalConn) Prepare(q string) (driver.Stmt, error) { c.prepared = true; return nil, nil }
func (c *minimalConn) Close() error                          { return nil }
func (c *minimalConn) Begin() (driver.Tx, error)             { c.began = true; return fakePGTx{}, nil }

func TestPostgresDriverWrapper(t *testing.T) {
	raw := &fakePGConn{}
	base := &fakePGDriver{conn: raw}
	drv := &pgRebindDriver{base: base}
	conn, err := drv.Open("dsn")
	if err != nil {
		t.Fatal(err)
	}
	wrapped := conn.(*pgRebindConn)
	if _, err := wrapped.Prepare("SELECT ?"); err == nil {
		t.Fatal("expected prepare error")
	}
	if _, err := wrapped.PrepareContext(context.Background(), "SELECT ?"); err == nil {
		t.Fatal("expected prepare context error")
	}
	if len(raw.prepared) != 2 || raw.prepared[0] != "SELECT $1" || raw.prepared[1] != "SELECT $1" {
		t.Fatalf("prepared queries = %v", raw.prepared)
	}
	if _, err := wrapped.ExecContext(context.Background(), "UPDATE t SET a=? WHERE b=?", nil); err != nil || raw.execSQL != "UPDATE t SET a=$1 WHERE b=$2" {
		t.Fatalf("exec sql=%q err=%v", raw.execSQL, err)
	}
	if _, err := wrapped.QueryContext(context.Background(), "SELECT ?", nil); err != nil || raw.querySQL != "SELECT $1" {
		t.Fatalf("query sql=%q err=%v", raw.querySQL, err)
	}
	if _, err := wrapped.BeginTx(context.Background(), driver.TxOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := wrapped.CheckNamedValue(&driver.NamedValue{}); err != nil {
		t.Fatal(err)
	}
	if err := wrapped.ResetSession(context.Background()); err == nil {
		t.Fatal("reset error expected")
	}
	if err := wrapped.Ping(context.Background()); err == nil {
		t.Fatal("ping error expected")
	}

	// Connector using DriverContext path.
	c, err := drv.OpenConnector("dsn")
	if err != nil {
		t.Fatal(err)
	}
	wrappedConnector := c.(*pgRebindConnector)
	if wrappedConnector.Driver() != drv {
		t.Fatal("connector driver mismatch")
	}
	base2 := &fakePGDriver{conn: &fakePGConn{}}
	drv2 := &pgRebindDriver{base: base2}
	if _, err := drv2.OpenConnector("dsn"); err != nil {
		t.Fatal(err)
	}

	// Connector fallback when base does not implement DriverContext.
	fallbackDriver := &pgRebindDriver{base: &fakePGDriver{conn: &fakePGConn{}}}
	fallback := &pgRebindConnector{driver: fallbackDriver, dsn: "dsn"}
	if _, err := fallback.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fallback.Driver() != fallbackDriver {
		t.Fatal("fallback connector driver mismatch")
	}
	if _, err := (&pgRebindConnector{base: &fakePGConnector{err: errors.New("connect fail")}, driver: fallbackDriver}).Connect(context.Background()); err == nil {
		t.Fatal("connector connect error expected")
	}
	// Base driver error propagation.
	if _, err := (&pgRebindDriver{base: &fakePGDriver{failOpen: errors.New("open fail")}}).Open("dsn"); err == nil {
		t.Fatal("open error expected")
	}
	if _, err := (&pgRebindDriver{base: &fakePGDriver{failOpen: errors.New("open fail")}}).OpenConnector("dsn"); err == nil {
		t.Fatal("open connector error expected")
	}

	// Non-optional driver.Conn fallbacks return zero values / ErrSkip.
	minimal := &minimalConn{}
	mc := &pgRebindConn{Conn: minimal}
	if _, err := mc.PrepareContext(context.Background(), "SELECT ?"); err != nil {
		t.Fatal(err)
	}
	if !minimal.prepared {
		t.Fatal("PrepareContext fallback did not call Prepare")
	}
	if _, err := mc.ExecContext(context.Background(), "UPDATE ?", nil); !errors.Is(err, driver.ErrSkip) {
		t.Fatalf("ExecContext fallback = %v", err)
	}
	if _, err := mc.QueryContext(context.Background(), "SELECT ?", nil); !errors.Is(err, driver.ErrSkip) {
		t.Fatalf("QueryContext fallback = %v", err)
	}
	if err := mc.CheckNamedValue(&driver.NamedValue{}); !errors.Is(err, driver.ErrSkip) {
		t.Fatalf("CheckNamedValue fallback = %v", err)
	}
	if _, err := mc.BeginTx(context.Background(), driver.TxOptions{}); err != nil || !minimal.began {
		t.Fatalf("BeginTx fallback err=%v began=%v", err, minimal.began)
	}
	if err := mc.ResetSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mc.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresOpenHelpers(t *testing.T) {
	db, err := openPostgresDB("postgres://user:pass@127.0.0.1:1/db?sslmode=disable", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("write pool max conns = %d", got)
	}
	db2, err := openPostgresDB("postgres://user:pass@127.0.0.1:1/db?sslmode=disable", 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := db2.Stats().MaxOpenConnections; got != 5 {
		t.Fatalf("write pool max conns = %d", got)
	}
	_ = db2.Close()
	_ = db.Close()
	readDB, err := openPostgresReadDB("postgres://user:pass@127.0.0.1:1/db?sslmode=disable", 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := readDB.Stats().MaxOpenConnections; got != 3 {
		t.Fatalf("read pool max conns = %d", got)
	}
	_ = readDB.Close()
}

func TestSavesEndpointBranches(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, _ := env.store.GetUser(1)
	data := []byte("save-one")
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "slot1.rpgsave", data, sha256bytes(data), "game", 3); err != nil {
		t.Fatal(err)
	}
	f, err := env.store.GetSaveFileByName(admin.ID, env.game.ID, "slot1.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/games/" + jsonNumber(env.game.ID) + "/saves"
	cookie := []*http.Cookie{env.cookie}
	expect := func(method, target string, body []byte, headers map[string]string, want int) *http.Response {
		t.Helper()
		res := env.request(method, "localhost", target, body, cookie, headers)
		if res.StatusCode != want {
			t.Fatalf("%s %s status=%d want %d body=%s", method, target, res.StatusCode, want, readBody(t, res))
		}
		return res
	}
	expect(http.MethodGet, base, nil, nil, 200).Body.Close()
	expect(http.MethodGet, base+"/bad", nil, nil, 400).Body.Close()
	expect(http.MethodGet, base+"/99999", nil, nil, 404).Body.Close()
	expect(http.MethodGet, base+"/99999/bogus", nil, nil, 404).Body.Close()
	sid := jsonNumber(f.ID)
	expect(http.MethodGet, base+"/"+sid, nil, nil, 405).Body.Close()
	if res := expect(http.MethodGet, base+"/"+sid+"/download", nil, nil, 200); readBody(t, res) != "save-one" {
		t.Fatal("download body mismatch")
	}
	expect(http.MethodGet, base+"/"+sid+"/revisions", nil, nil, 200).Body.Close()
	expect(http.MethodGet, base+"/"+sid+"/revisions/bad/download", nil, nil, 400).Body.Close()
	expect(http.MethodGet, base+"/"+sid+"/revisions/99/download", nil, nil, 404).Body.Close()
	expect(http.MethodGet, base+"/"+sid+"/revisions/1/download", nil, nil, 200).Body.Close()
	expect(http.MethodPost, base+"/"+sid+"/restore", []byte("{bad"), extraJSONHeaders, 400).Body.Close()
	expect(http.MethodPost, base+"/"+sid+"/restore", jsonBody(t, map[string]int{"version": 99}), extraJSONHeaders, 404).Body.Close()
	expect(http.MethodPost, base+"/"+sid+"/restore", jsonBody(t, map[string]int{"version": 1}), extraJSONHeaders, 200).Body.Close()
	expect(http.MethodGet, base+"/"+sid+"/unknown", nil, nil, 404).Body.Close()

	// Import validation and multipart upload.
	expect(http.MethodPost, base, []byte("plain"), map[string]string{"Origin": "http://localhost", "Content-Type": "text/plain"}, 400).Body.Close()
	empty := &bytes.Buffer{}
	mw := multipart.NewWriter(empty)
	_ = mw.Close()
	expect(http.MethodPost, base, empty.Bytes(), map[string]string{"Origin": "http://localhost", "Content-Type": mw.FormDataContentType()}, 400).Body.Close()
	var body bytes.Buffer
	ct := multipartWriter(t, &body, "imported.rpgsave", []byte("imported"))
	res := expect(http.MethodPost, base, body.Bytes(), map[string]string{"Origin": "http://localhost", "Content-Type": ct}, 200)
	res.Body.Close()
	// Oversized single file.
	env.app.cfg.MaxSaveBytes = 4
	var bigBody bytes.Buffer
	bigCT := multipartWriter(t, &bigBody, "big.rpgsave", []byte("12345"))
	expect(http.MethodPost, base, bigBody.Bytes(), map[string]string{"Origin": "http://localhost", "Content-Type": bigCT}, 413).Body.Close()
	env.app.cfg.MaxSaveBytes = 1 << 20

	// Delete save.
	expect(http.MethodDelete, base+"/"+sid, nil, extraJSONHeaders, 200).Body.Close()
	// Delete missing save returns 404.
	expect(http.MethodDelete, base+"/99999", nil, extraJSONHeaders, 404).Body.Close()
}

func TestRuntimeUploadHandlerBranches(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	headers := map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"}
	do := func(method, target, chunkOffset string, body []byte, extra map[string]string) *http.Response {
		t.Helper()
		h := map[string]string{"Origin": "http://" + host}
		for k, v := range extra {
			h[k] = v
		}
		if chunkOffset != "" {
			h["X-RMO-Chunk-Offset"] = chunkOffset
		}
		return env.request(method, host, target, body, []*http.Cookie{rt}, h)
	}
	base := "/_rmo/api/uploads"
	res := do(http.MethodPost, base, "", []byte("{bad"), map[string]string{"Content-Type": "text/plain"})
	if res.StatusCode != 400 {
		t.Fatalf("malformed upload JSON status=%d", res.StatusCode)
	}
	res.Body.Close()
	for _, tc := range []struct {
		body    any
		want    int
		headers map[string]string
	}{
		{map[string]any{"name": "../bad.rpgsave", "total_size": 1}, 400, headers},
		{map[string]any{"name": "a.rpgsave", "total_size": -1}, 400, headers},
		{map[string]any{"name": "a.rpgsave", "total_size": 1, "encoding": "br"}, 400, headers},
		{map[string]any{"name": "a.rpgsave", "base_version": 0, "total_size": 4}, 200, headers},
	} {
		res := do(http.MethodPost, base, "", jsonBody(t, tc.body), tc.headers)
		if res.StatusCode != tc.want {
			t.Fatalf("create upload %v status=%d want %d body=%s", tc.body, res.StatusCode, tc.want, readBody(t, res))
		}
		res.Body.Close()
	}
	// Resume returns existing session when the part file size matches.
	var created struct {
		ID       string `json:"id"`
		Received int64  `json:"received"`
	}
	res = do(http.MethodPost, base, "", jsonBody(t, map[string]any{"name": "resume.rpgsave", "base_version": 0, "total_size": 6}), headers)
	if res.StatusCode != 200 {
		t.Fatalf("create resume status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if err := decodeJSONBody(res, &created); err != nil {
		t.Fatal(err)
	}
	res = do(http.MethodPost, base, "", jsonBody(t, map[string]any{"name": "resume.rpgsave", "base_version": 0, "total_size": 6}), headers)
	if res.StatusCode != 200 {
		t.Fatalf("resume create status=%d", res.StatusCode)
	}
	var resumed struct {
		ID       string `json:"id"`
		Received int64  `json:"received"`
	}
	if err := decodeJSONBody(res, &resumed); err != nil || resumed.ID != created.ID || resumed.Received != 0 {
		t.Fatalf("resumed = %+v err=%v", resumed, err)
	}
	// Partial write, then offset mismatch, then oversize, then complete.
	res = do(http.MethodPut, base+"/"+created.ID, "0", []byte("abc"), nil)
	if res.StatusCode != 200 {
		t.Fatalf("partial upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = do(http.MethodPost, base, "", jsonBody(t, map[string]any{"name": "resume.rpgsave", "base_version": 0, "total_size": 6}), headers)
	if res.StatusCode != 200 || decodeJSONBody(res, &resumed) != nil || resumed.Received != 3 {
		t.Fatalf("resume after partial = %+v", resumed)
	}
	res = do(http.MethodPut, base+"/"+created.ID, "0", []byte("x"), nil)
	if res.StatusCode != 409 {
		t.Fatalf("offset mismatch status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = do(http.MethodPut, base+"/"+created.ID, "3", []byte("toolong"), nil)
	if res.StatusCode != 413 {
		t.Fatalf("oversize chunk status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = do(http.MethodPut, base+"/"+created.ID, "3", []byte("def"), nil)
	if res.StatusCode != 200 {
		t.Fatalf("complete upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Invalid session paths and method checks.
	for _, tc := range []struct {
		method, target, offset string
		body                   []byte
		want                   int
	}{
		{http.MethodGet, base + "/" + created.ID, "", nil, 405},
		{http.MethodGet, base + "/bad", "", nil, 400},
		{http.MethodPut, base + "/0123456789abcdef", "", []byte("x"), 404},
		{http.MethodPut, base + "/0123456789abcdef", "bad", []byte("x"), 404},
		{http.MethodGet, "/_rmo/api/uploadsx", "", nil, 404},
	} {
		res = do(tc.method, tc.target, tc.offset, tc.body, nil)
		if res.StatusCode != tc.want {
			t.Fatalf("%s %s status=%d want %d body=%s", tc.method, tc.target, res.StatusCode, tc.want, readBody(t, res))
		}
		res.Body.Close()
	}
	// Missing offset header for an existing session.
	sess, err := env.store.CreateUploadSession(1, env.game.ID, "hdr.rpgsave", 0, 2, "game", "")
	if err != nil {
		t.Fatal(err)
	}
	res = do(http.MethodPut, base+"/"+sess.ID, "", []byte("a"), nil)
	if res.StatusCode != 400 {
		t.Fatalf("missing offset status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = do(http.MethodPut, base+"/"+sess.ID, "bad", []byte("a"), nil)
	if res.StatusCode != 400 {
		t.Fatalf("bad offset status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Gzip session with invalid compressed bytes, expired session, and cleanup.
	gz, err := env.store.CreateUploadSession(1, env.game.ID, "gz.rpgsave", 0, 4, "game", "gzip")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.app.uploadPartPath(gz.ID), []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	res = do(http.MethodPut, base+"/"+gz.ID, "0", []byte("nope"), nil)
	if res.StatusCode != 400 {
		t.Fatalf("bad gzip status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.db.Exec(`UPDATE upload_sessions SET created_at=? WHERE id=?`, now()-uploadSessionTTL-10, sess.ID); err != nil {
		t.Fatal(err)
	}
	res = do(http.MethodPut, base+"/"+sess.ID, "0", []byte("ab"), nil)
	if res.StatusCode != 404 {
		t.Fatalf("expired upload status=%d", res.StatusCode)
	}
	res.Body.Close()
	expired, err := env.store.CreateUploadSession(1, env.game.ID, "old.rpgsave", 0, 2, "game", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`UPDATE upload_sessions SET created_at=? WHERE id=?`, now()-uploadSessionTTL-10, expired.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.app.uploadPartPath(expired.ID), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.app.cleanupExpiredUploads()
	if _, err := os.Stat(env.app.uploadPartPath(expired.ID)); !os.IsNotExist(err) {
		t.Fatalf("expired part file still exists: %v", err)
	}
}

func decodeJSONBody(res *http.Response, out any) error {
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	return jsonUnmarshal(b, out)
}

func jsonUnmarshal(b []byte, out any) error {
	return json.Unmarshal(b, out)
}

func TestRestoreValidationAndRefreshAndCoverBranches(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	restorePath := "/api/v1/admin/restore"
	// Empty body, non-SQLite garbage, and a valid empty-schema SQLite file.
	for _, body := range [][]byte{{}, []byte("not a sqlite database")} {
		res := env.request(http.MethodPost, "localhost", restorePath, body, []*http.Cookie{env.cookie},
			map[string]string{"Origin": "http://localhost"})
		if res.StatusCode != 400 {
			t.Fatalf("restore invalid body status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	emptyDBDir := t.TempDir()
	emptyStore, err := OpenStore(emptyDBDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = emptyStore.Close()
	emptyBytes, err := os.ReadFile(filepath.Join(emptyDBDir, "rmo.db"))
	if err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", restorePath, emptyBytes, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("restore userless backup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Refresh local game, missing dir and unconfigured S3.
	refreshPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/refresh"
	res = env.request(http.MethodPost, "localhost", refreshPath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("refresh local status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	missingRoot := filepath.Join(t.TempDir(), "missing")
	missingGame, err := env.store.CreateGame(Game{
		Key: "missinggame", Name: "Missing", Engine: "mv", RootPath: missingRoot, WebRoot: missingRoot, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(missingGame.ID)+"/refresh", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("refresh missing status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	s3Game, err := env.store.CreateGame(Game{
		Key: "s3refresh", Name: "S3", Engine: "mv", RootPath: "s3://b/p", WebRoot: "s3://b/p",
		Enabled: true, StorageKind: "s3", S3Bucket: "b", S3Prefix: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(s3Game.ID)+"/refresh", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("refresh s3 unconfigured status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Cover upload validation and unsupported method.
	coverPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/cover"
	res = env.request(http.MethodPut, "localhost", coverPath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 405 {
		t.Fatalf("cover PUT status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", coverPath, []byte("not an image"), []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost", "Content-Type": "application/octet-stream"})
	if res.StatusCode != 400 {
		t.Fatalf("cover invalid data status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Multipart without a cover file / wrong field.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("other", "x")
	_ = mw.Close()
	res = env.request(http.MethodPost, "localhost", coverPath, buf.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost", "Content-Type": mw.FormDataContentType()})
	if res.StatusCode != 400 {
		t.Fatalf("cover missing form file status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/99999/cover", []byte("x"), []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("cover missing game status=%d", res.StatusCode)
	}
	res.Body.Close()
}
