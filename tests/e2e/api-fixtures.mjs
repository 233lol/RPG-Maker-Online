// Self-contained API regression using synthetic MV/MZ fixture games and a
// freshly built server binary. No real games or browser required.
//   RMO_BIN=./rmo node tests/e2e/api-fixtures.mjs
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { createFixtureGames } from "../fixtures/games.mjs";
import { waitForServer } from "./process.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const bin = process.env.RMO_BIN || path.join(repoRoot, process.platform === "win32" ? "rmo.exe" : "rmo");
const port = Number(process.env.RMO_TEST_PORT || 18090);
const BASE = `http://127.0.0.1:${port}`;

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-fixture-"));
const fixtures = createFixtureGames(path.join(tmp, "games"));
const dataDir = path.join(tmp, "data");

let cookie = "";
function absorbCookies(res) {
  const setCookies = typeof res.headers.getSetCookie === "function" ? res.headers.getSetCookie() : [res.headers.get("set-cookie")];
  for (const raw of setCookies || []) {
    if (!raw) continue;
    const part = raw.split(";")[0];
    if (part.startsWith("rmo_session=")) cookie = part;
  }
}
async function api(pathname, opts = {}) {
  const headers = new Headers(opts.headers || {});
  if (cookie) headers.set("Cookie", cookie);
  if (opts.method && opts.method !== "GET") headers.set("Origin", BASE);
  let body = opts.body;
  if (
    body &&
    typeof body === "object" &&
    !(body instanceof FormData) &&
    !(body instanceof Blob) &&
    !(body instanceof Uint8Array) &&
    !(body instanceof ArrayBuffer)
  ) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(body);
  }
  const res = await fetch(BASE + "/api/v1" + pathname, { ...opts, headers, body });
  absorbCookies(res);
  return res;
}
const child = spawn(bin, ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", fixtures.root, "-backup-hours", "0"], {
  cwd: repoRoot,
  stdio: ["ignore", "pipe", "pipe"],
});
let logs = "";
child.stdout.on("data", (d) => (logs += d));
child.stderr.on("data", (d) => (logs += d));

async function main() {
  await waitForServer(BASE, child);

  let res = await api("/status");
  let status = await res.json();
  assert.equal(status.needs_setup, true, "fresh fixture instance needs setup");

  res = await api("/setup", { method: "POST", body: { username: "admin", password: "admin12345" } });
  assert.equal(res.status, 201, "setup admin");
  assert.ok(cookie, "session cookie after setup");

  res = await api("/admin/scan", { method: "POST", body: { path: fixtures.root } });
  assert.equal(res.status, 200, "scan fixture root");
  const candidates = (await res.json()).candidates;
  assert.equal(candidates.length, 2, "two synthetic fixture games detected");
  const paths = candidates.map((c) => c.path);

  res = await api("/admin/games", { method: "POST", body: { paths } });
  assert.equal(res.status, 200, "register fixture games");
  const registered = await res.json();
  assert.equal(registered.added.length, 2, "both fixture games registered");

  res = await api("/games");
  const games = (await res.json()).games;
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "MV and MZ fixtures listed");

  // Upload a save, create a snapshot and check lifecycle usage.
  const form = new FormData();
  form.append("files", new Blob(["fixture-save-content"]), "file1.rpgsave");
  res = await api(`/games/${mv.id}/saves`, { method: "POST", body: form });
  assert.equal(res.status, 200, "upload synthetic save");

  res = await api(`/games/${mv.id}/snapshots`, { method: "POST", body: { name: "fixture snapshot", note: "" } });
  assert.equal(res.status, 201, "create synthetic snapshot");

  res = await api("/me/storage");
  assert.equal(res.status, 200, "storage usage endpoint");
  const usage = (await res.json()).storage;
  assert.equal(usage.save_count, 1, "one active save");
  assert.equal(usage.snapshot_count, 1, "one snapshot");
  assert.ok(usage.total_bytes >= usage.save_bytes + usage.snapshot_bytes, "lifecycle total bytes");

  res = await api("/admin/users");
  assert.equal(res.status, 200, "admin user list");
  const admin = (await res.json()).users.find((u) => u.username === "admin");
  assert.equal(admin.save_count, 1, "admin list reports saves");
  assert.equal(admin.total_bytes, usage.total_bytes, "admin list reports lifecycle usage");

  // Admin overview reports data-directory disk status and storage secrets key metadata.
  res = await api("/admin/overview");
  assert.equal(res.status, 200, "admin overview");
  const overview = await res.json();
  assert.ok(overview.disk && overview.disk.min_free_bytes === 256 * 1024 * 1024, "overview disk status");
  assert.equal(typeof overview.disk.checked, "boolean", "disk check availability flag");
  if (overview.disk.checked) {
    assert.ok(overview.disk.free_bytes > 0, "overview disk free bytes");
    assert.equal(typeof overview.disk.low, "boolean", "overview disk low flag");
  }
  res = await api("/admin/storage-backends");
  assert.equal(res.status, 200, "storage backend list");
  const backends = await res.json();
  assert.match(backends.storage_secrets_key_fingerprint, /^[0-9a-f]{16}$/, "storage secrets key fingerprint");
  assert.equal(typeof backends.storage_secrets_key_source, "string", "storage secrets key source");

  // Backup download must be a SQLite database.
  res = await api("/admin/backup");
  assert.equal(res.status, 200, "download backup");
  const backup = new Uint8Array(await res.arrayBuffer());
  assert.ok(backup.length > 100, "backup has content");
  assert.equal(Buffer.from(backup.subarray(0, 16)).toString("latin1"), "SQLite format 3\u0000", "backup is SQLite");

  // Restore the backup after mutating the live database.
  res = await api(`/games/${mv.id}/saves`);
  const saved = (await res.json()).saves.find((s) => s.name === "file1.rpgsave" && !s.deleted);
  assert.ok(saved, "uploaded save present");
  res = await api(`/games/${mv.id}/saves/${saved.id}`, { method: "DELETE" });
  assert.equal(res.status, 200, "delete save before restore");

  res = await api("/admin/restore", { method: "POST", body: backup, headers: { "Content-Type": "application/octet-stream" } });
  assert.equal(res.status, 200, "restore backup");
  const restored = await res.json();
  assert.equal(restored.relogin_required, true, "restore requires relogin");

  res = await api("/me");
  assert.equal(res.status, 401, "old session revoked after restore");

  res = await api("/login", { method: "POST", body: { username: "admin", password: "admin12345" } });
  assert.equal(res.status, 200, "login after restore");
  assert.ok(cookie, "new session cookie after restore");
  res = await api(`/games/${mv.id}/saves`);
  const after = (await res.json()).saves.find((s) => s.name === "file1.rpgsave" && !s.deleted);
  assert.ok(after, "save restored from backup");
  console.log("synthetic fixture API regression OK");
}

try {
  await main();
} catch (err) {
  console.error("FIXTURE API TEST FAILED:", err);
  if (logs) console.error(logs.slice(-4000));
  process.exitCode = 1;
} finally {
  child.kill("SIGTERM");
  await new Promise((r) => {
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
      r();
    }, 5000);
    child.once("exit", () => {
      clearTimeout(timer);
      r();
    });
  });
  fs.rmSync(tmp, { recursive: true, force: true });
}
