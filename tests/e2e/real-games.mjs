// Runs real-game E2E regressions against the cached MV/MZ games fetched by
// scripts/fetch-test-games.mjs. Starts its own server on a temporary data dir,
// registers both games, then executes the requested E2E scripts.
//
//   node tests/e2e/real-games.mjs                 # default suite
//   node tests/e2e/real-games.mjs smoke cheat     # selected scripts
//
// Env: RMO_BIN, RMO_BROWSER, RMO_HEADLESS, RMO_TEST_GAMES_DIR, RMO_TEST_PORT.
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
const basePort = Number(process.env.RMO_TEST_PORT || 18095);
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";
const DEFAULT_SCRIPTS = [
  "smoke",
  "gameplay",
  "archive",
  "convert",
  "pathmode",
  "upload",
  "extended",
  "journal",
  "cheat",
  "compat",
  "tablet",
  "runtime-ui",
  "snapshots",
  "reviews-announcements",
  "features",
  "fresh-ui",
];
const selected = process.argv.slice(2).filter((a) => !a.startsWith("-"));
const scripts = selected.length ? selected : DEFAULT_SCRIPTS;

function fail(msg) {
  console.error(`[real-games] ${msg}`);
  process.exit(1);
}

if (!fs.existsSync(bin)) fail(`server binary not found: ${bin} (build it first or set RMO_BIN)`);
if (!fs.existsSync(gamesDir)) fail(`game cache not found: ${gamesDir} (run: node scripts/fetch-test-games.mjs)`);
for (const id of ["gamedev-the-beginning", "hitori"]) {
  if (!fs.existsSync(path.join(gamesDir, id, "index.html"))) {
    fail(`missing ${id} in ${gamesDir}; run: node scripts/fetch-test-games.mjs`);
  }
}
for (const name of scripts) {
  if (!fs.existsSync(path.join(e2eDir, `${name}.mjs`))) fail(`unknown E2E script: ${name}`);
}

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-real-games-"));
const shotsDir = process.env.RMO_SHOTS || path.join(tmpRoot, "shots");
fs.mkdirSync(shotsDir, { recursive: true });

function startServer(dataDir, port, libraryRoots = gamesDir) {
  // Write logs to a file instead of a pipe: runScript uses spawnSync, which
  // blocks this process and would otherwise let the server block on a full
  // stdout pipe after enough test traffic.
  const logFile = path.join(tmpRoot, `server-${port}.log`);
  const logFd = fs.openSync(logFile, "a");
  const child = spawn(bin, ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", libraryRoots, "-backup-hours", "0"], {
    cwd: repoRoot,
    stdio: ["ignore", logFd, logFd],
  });
  fs.closeSync(logFd);
  child.getLogs = () => (fs.existsSync(logFile) ? fs.readFileSync(logFile, "utf8") : "");
  return child;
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

function makeApiClient(base) {
  let cookie = "";
  function absorbCookies(res) {
    const setCookies = typeof res.headers.getSetCookie === "function" ? res.headers.getSetCookie() : [res.headers.get("set-cookie")];
    for (const raw of setCookies || []) {
      if (!raw) continue;
      const part = raw.split(";")[0];
      if (part.startsWith("rmo_session=")) cookie = part;
    }
  }
  return async function api(pathname, opts = {}) {
    const headers = new Headers(opts.headers || {});
    if (cookie) headers.set("Cookie", cookie);
    if (opts.method && opts.method !== "GET") headers.set("Origin", base);
    let body = opts.body;
    if (body && typeof body === "object" && !(body instanceof FormData)) {
      headers.set("Content-Type", "application/json");
      body = JSON.stringify(body);
    }
    const res = await fetch(base + "/api/v1" + pathname, { ...opts, headers, body });
    absorbCookies(res);
    return res;
  };
}

function runScript(name, env) {
  console.log(`\n[real-games] === ${name}.mjs ===`);
  const res = spawnSync(process.execPath, [path.join(e2eDir, `${name}.mjs`)], {
    cwd: repoRoot,
    env: { ...process.env, ...env },
    stdio: "inherit",
  });
  if (res.error) throw res.error;
  if (res.status !== 0) throw new Error(`${name}.mjs exited with ${res.status ?? res.signal}`);
}

async function expectStatus(res, expected, label) {
  if (res.status !== expected) throw new Error(`${label} failed (${res.status}): ${await res.text()}`);
}

async function launchAndRegister(base) {
  const api = makeApiClient(base);
  const status = await (await api("/status")).json();
  if (status.needs_setup) {
    await expectStatus(await api("/setup", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } }), 201, "setup");
  } else {
    await expectStatus(await api("/login", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } }), 200, "login");
  }
  const scan = await api("/admin/scan", { method: "POST", body: { path: gamesDir } });
  await expectStatus(scan, 200, "scan");
  const candidates = (await scan.json()).candidates || [];
  const paths = candidates.map((c) => c.path);
  assert.ok(paths.length >= 2, `expected two scanned games, got ${paths.length}`);
  const register = await api("/admin/games", { method: "POST", body: { paths } });
  await expectStatus(register, 200, "register");
  const games = (await (await api("/games")).json()).games || [];
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "registered cache should contain one MV and one MZ game");
  return { api, mv, mz, candidates };
}

async function mainSuite() {
  const port = basePort;
  const BASE = `http://127.0.0.1:${port}`;
  const dataDir = path.join(tmpRoot, "data");
  const child = startServer(dataDir, port);
  try {
    await waitForServer(BASE, child);
    const { mv, mz, candidates } = await launchAndRegister(BASE);
    const mvCand = candidates.find((c) => c.engine === "mv");
    const mzCand = candidates.find((c) => c.engine === "mz");
    const mvRoot = path.resolve(mvCand?.path || path.join(gamesDir, "gamedev-the-beginning"));
    const mzRoot = path.resolve(mzCand?.path || path.join(gamesDir, "hitori"));
    const mvWebRoot = fs.existsSync(path.join(mvRoot, "www", "index.html")) ? path.join(mvRoot, "www") : mvRoot;
    const mzWebRoot = fs.existsSync(path.join(mzRoot, "www", "index.html")) ? path.join(mzRoot, "www") : mzRoot;
    const env = {
      RMO_BASE: BASE,
      RMO_USER: ADMIN_USER,
      RMO_PASS: ADMIN_PASS,
      RMO_GAMES: `${mv.id},${mz.id}`,
      RMO_MV_ROOT: mvRoot,
      RMO_MZ_ROOT: mzRoot,
      RMO_MV_DIR: path.join(mvWebRoot, "save"),
      RMO_MZ_DIR: path.join(mzWebRoot, "save"),
      RMO_GAME_PATH: mvRoot,
      RMO_SHOTS: shotsDir,
      RMO_BIN: bin,
      RMO_TEST_GAMES_DIR: gamesDir,
      RMO_ARCHIVE_PORT: String(basePort + 2),
      RMO_CONVERT_PORT: String(basePort + 3),
      RMO_PATHMODE_PORT: String(basePort + 4),
      RMO_UPLOAD_PORT: String(basePort + 5),
    };
    console.log(`[real-games] registered MV=${mv.id} (${mv.name}), MZ=${mz.id} (${mz.name})`);
    for (const name of scripts.filter((s) => s !== "fresh-ui")) {
      try {
        runScript(name, env);
      } catch (err) {
        console.error("[real-games] server log tail:\n" + child.getLogs().slice(-4000));
        throw err;
      }
    }
  } finally {
    if (child.exitCode !== null && child.exitCode !== 0) {
      console.error("[real-games] server log tail:\n" + child.getLogs().slice(-4000));
    }
    await stopServer(child);
  }
}

async function freshUiSuite() {
  const port = basePort + 1;
  const BASE = `http://127.0.0.1:${port}`;
  const dataDir = path.join(tmpRoot, "fresh-data");
  const emptyRoots = path.join(tmpRoot, "fresh-library");
  fs.mkdirSync(emptyRoots, { recursive: true });
  const child = startServer(dataDir, port, emptyRoots);
  try {
    await waitForServer(BASE, child);
    try {
      runScript("fresh-ui", {
        RMO_BASE: BASE,
        RMO_USER: ADMIN_USER,
        RMO_PASS: ADMIN_PASS,
        RMO_GAME_PATH: path.join(gamesDir, "gamedev-the-beginning"),
        RMO_SHOTS: shotsDir,
      });
    } catch (err) {
      console.error("[real-games] server log tail:\n" + child.getLogs().slice(-4000));
      throw err;
    }
  } finally {
    if (child.exitCode !== null && child.exitCode !== 0) {
      console.error("[real-games] server log tail:\n" + child.getLogs().slice(-4000));
    }
    await stopServer(child);
  }
}

try {
  if (scripts.some((s) => s !== "fresh-ui")) await mainSuite();
  if (scripts.includes("fresh-ui")) await freshUiSuite();
  console.log(`\n[real-games] PASSED: ${scripts.join(", ")}`);
} catch (err) {
  console.error("[real-games] FAILED:", err.message || err);
  process.exitCode = 1;
} finally {
  fs.rmSync(tmpRoot, { recursive: true, force: true });
}
