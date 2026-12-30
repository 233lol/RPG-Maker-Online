// Real-game path-routing regression: starts an isolated server with
// `-game-routing=path`, registers the cached real MV/MZ games, verifies launch
// tickets redirect to `/play/<key>/...`, then runs the full real-game gameplay
// E2E (title/audio/menu/map transfer/save/reload) under the path prefix.
//
// Env: RMO_BIN, RMO_BROWSER, RMO_HEADLESS, RMO_TEST_GAMES_DIR,
//      RMO_PATHMODE_PORT (default 18099).
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { waitForServer } from "./process.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const e2eDir = path.dirname(fileURLToPath(import.meta.url));
const bin = process.env.RMO_BIN || path.join(repoRoot, process.platform === "win32" ? "rmo.exe" : "rmo");
const gamesDir = path.resolve(process.env.RMO_TEST_GAMES_DIR || path.join(repoRoot, "test-games"));
const port = Number(process.env.RMO_PATHMODE_PORT || 18099);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";

function fail(msg) {
  console.error(`[pathmode] ${msg}`);
  process.exit(1);
}

if (!fs.existsSync(bin)) fail(`server binary not found: ${bin} (build it first or set RMO_BIN)`);
for (const id of ["gamedev-the-beginning", "hitori"]) {
  if (!fs.existsSync(path.join(gamesDir, id, "index.html"))) {
    fail(`missing ${id} in ${gamesDir}; run: node scripts/fetch-test-games.mjs`);
  }
}

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-real-pathmode-"));
const dataDir = path.join(tmpRoot, "data");
const logFile = path.join(tmpRoot, "server.log");

let cookie = "";
async function api(pathname, opts = {}) {
  const headers = new Headers(opts.headers || {});
  if (cookie) headers.set("Cookie", cookie);
  if (opts.method && opts.method !== "GET") headers.set("Origin", BASE);
  let body = opts.body;
  if (body && typeof body === "object" && !(body instanceof FormData)) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(body);
  }
  const res = await fetch(BASE + "/api/v1" + pathname, { ...opts, headers, body });
  for (const raw of res.headers.getSetCookie?.() || []) {
    const part = raw.split(";")[0];
    if (part.startsWith("rmo_session=")) cookie = part;
  }
  return res;
}

async function stopServer(child) {
  if (!child || child.exitCode !== null) return;
  child.kill();
  await new Promise((resolve) => {
    const timer = setTimeout(() => {
      try {
        child.kill("SIGKILL");
      } catch {}
      resolve();
    }, 5000);
    child.once("exit", () => {
      clearTimeout(timer);
      resolve();
    });
  });
}

let child = null;
try {
  const logFd = fs.openSync(logFile, "a");
  child = spawn(
    bin,
    ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", gamesDir, "-game-routing=path", "-backup-hours", "0"],
    { cwd: repoRoot, stdio: ["ignore", logFd, logFd] }
  );
  fs.closeSync(logFd);
  await waitForServer(BASE, child);

  const status = await (await api("/status")).json();
  if (status.needs_setup) {
    const setup = await api("/setup", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } });
    assert.equal(setup.status, 201, "setup");
  } else {
    const login = await api("/login", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } });
    assert.equal(login.status, 200, "login");
  }
  const scan = await api("/admin/scan", { method: "POST", body: { path: gamesDir } });
  assert.equal(scan.status, 200, "scan real games");
  const candidates = (await scan.json()).candidates || [];
  assert.equal(candidates.length, 2, `scan found two real games, got ${candidates.length}`);
  const register = await api("/admin/games", { method: "POST", body: { paths: candidates.map((c) => c.path) } });
  assert.equal(register.status, 200, "register real games");
  const games = (await (await api("/games")).json()).games || [];
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "registered games include one MV and one MZ game");

  for (const game of [mv, mz]) {
    const launch = await fetch(`${BASE}/launch/${game.id}`, {
      method: "POST",
      headers: cookie ? { Cookie: cookie } : {},
      redirect: "manual",
    });
    assert.equal(launch.status, 303, `${game.engine} path-mode launch status`);
    const location = launch.headers.get("location") || "";
    console.log(`[pathmode] ${game.engine} launch location: ${location}`);
    assert.ok(location.startsWith(`/play/${game.key}/_rmo/enter?ticket=`), `${game.engine} launch redirects to path-mode URL: ${location}`);
  }

  console.log("[pathmode] running full real-game gameplay checks under /play/<key>/");
  const res = spawnSync(process.execPath, [path.join(e2eDir, "gameplay.mjs")], {
    cwd: repoRoot,
    env: {
      ...process.env,
      RMO_BASE: BASE,
      RMO_USER: ADMIN_USER,
      RMO_PASS: ADMIN_PASS,
    },
    stdio: "inherit",
  });
  if (res.error) throw res.error;
  if (res.status !== 0) throw new Error(`gameplay.mjs exited with ${res.status ?? res.signal}`);
  console.log("\nREAL GAME PATH-MODE CHECKS PASSED");
} catch (err) {
  console.error("[pathmode] FAILED:", err.message || err);
  if (fs.existsSync(logFile)) console.error("[pathmode] server log tail:\n" + fs.readFileSync(logFile, "utf8").slice(-4000));
  process.exitCode = 1;
} finally {
  await stopServer(child);
  fs.rmSync(tmpRoot, { recursive: true, force: true });
}
