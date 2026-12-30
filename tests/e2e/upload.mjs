// Real-game archive upload regression: builds a wrapper-directory `.tar` of the
// cached real MV game, uploads it through `POST /api/v1/admin/games/upload`,
// polls the conversion job, verifies the created pack game/metadata/audit and
// runs the uploaded game from its server-generated `.rmopk`.
//
// Env: RMO_BIN, RMO_BROWSER, RMO_HEADLESS, RMO_TEST_GAMES_DIR,
//      RMO_UPLOAD_PORT (default 18100).
import { spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { launchBrowser } from "./common.mjs";
import { waitForServer } from "./process.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const bin = process.env.RMO_BIN || path.join(repoRoot, process.platform === "win32" ? "rmo.exe" : "rmo");
const gamesDir = path.resolve(process.env.RMO_TEST_GAMES_DIR || path.join(repoRoot, "test-games"));
const port = Number(process.env.RMO_UPLOAD_PORT || 18100);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";
const TAR_PREFIX = "GameDev-Release/";
const IGNORED_CONSOLE_ERRORS = [/Permissions policy violation: unload is not allowed/i];

function fail(msg) {
  console.error(`[upload] ${msg}`);
  process.exit(1);
}

const sourceDir = path.join(gamesDir, "gamedev-the-beginning");
if (!fs.existsSync(bin)) fail(`server binary not found: ${bin} (build it first or set RMO_BIN)`);
if (!fs.existsSync(path.join(sourceDir, "index.html"))) {
  fail(`missing gamedev-the-beginning in ${gamesDir}; run: node scripts/fetch-test-games.mjs`);
}

function formatOctal(value, width) {
  return value.toString(8).padStart(width - 1, "0") + "\0";
}

function tarHeader(relPath, size) {
  const name = Buffer.from(relPath, "utf8");
  assert.ok(name.length <= 100, `tar path too long: ${relPath}`);
  const header = Buffer.alloc(512, 0);
  name.copy(header, 0);
  header.write(formatOctal(0o644, 8), 100, "ascii");
  header.write(formatOctal(0, 8), 108, "ascii");
  header.write(formatOctal(0, 8), 116, "ascii");
  header.write(formatOctal(size, 12), 124, "ascii");
  header.write(formatOctal(Math.floor(Date.now() / 1000), 12), 136, "ascii");
  header.fill(0x20, 148, 156);
  header.write("0", 156, "ascii");
  header.write("ustar\0", 257, "ascii");
  header.write("00", 263, "ascii");
  let checksum = 0;
  for (const byte of header) checksum += byte;
  header.write(checksum.toString(8).padStart(6, "0") + "\0 ", 148, "ascii");
  return header;
}

function buildGameTar(rootDir) {
  const files = [];
  const walk = (dir, rel) => {
    const entries = fs.readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name));
    for (const entry of entries) {
      if (entry.name === "save" || entry.name === "cheat-settings" || entry.name === "node_modules" || entry.name.startsWith(".")) {
        continue;
      }
      const nextRel = rel ? `${rel}/${entry.name}` : entry.name;
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) walk(full, nextRel);
      else if (entry.isFile()) files.push({ rel: `${TAR_PREFIX}${nextRel}`, full });
    }
  };
  walk(rootDir, "");
  assert.ok(files.length > 300, `expected real game files, got ${files.length}`);
  const parts = [];
  for (const file of files) {
    const data = fs.readFileSync(file.full);
    parts.push(tarHeader(file.rel, data.length));
    parts.push(data);
    const pad = (512 - (data.length % 512)) % 512;
    if (pad) parts.push(Buffer.alloc(pad, 0));
  }
  parts.push(Buffer.alloc(1024, 0));
  return { buffer: Buffer.concat(parts), fileCount: files.length };
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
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

function watchPage(page) {
  const state = { consoleErrors: [], pageErrors: [], requestFailures: [] };
  page.on("dialog", (d) => d.accept().catch(() => {}));
  page.on("console", (m) => {
    if (m.type() === "error" && !IGNORED_CONSOLE_ERRORS.some((re) => re.test(m.text()))) state.consoleErrors.push(m.text());
  });
  page.on("pageerror", (e) => state.pageErrors.push(e.message));
  page.on("response", (r) => {
    if (r.status() >= 400 && !r.url().includes("favicon")) state.requestFailures.push(`${r.status()} ${r.url()}`);
  });
  page.on("requestfailed", (r) => {
    if (!r.url().includes("favicon")) state.requestFailures.push(`FAILED ${r.url()} ${r.failure()?.errorText || ""}`);
  });
  return state;
}

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-real-upload-"));
const dataDir = path.join(tmpRoot, "data");
const emptyLibrary = path.join(tmpRoot, "library");
const logFile = path.join(tmpRoot, "server.log");
fs.mkdirSync(emptyLibrary, { recursive: true });

let child = null;
let browser = null;
try {
  const originalIndexHash = crypto
    .createHash("sha256")
    .update(fs.readFileSync(path.join(sourceDir, "index.html")))
    .digest("hex");
  const { buffer: tarBuffer, fileCount } = buildGameTar(sourceDir);
  console.log(`[upload] built real MV tar: ${fileCount} files, ${(tarBuffer.length / 1024 / 1024).toFixed(1)} MiB`);

  const logFd = fs.openSync(logFile, "a");
  child = spawn(bin, ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", emptyLibrary, "-backup-hours", "0"], {
    cwd: repoRoot,
    stdio: ["ignore", logFd, logFd],
  });
  fs.closeSync(logFd);
  await waitForServer(BASE, child);

  browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({ viewport: { width: 1280, height: 820 } });
  const req = context.request;
  const status = await (await req.get(`${BASE}/api/v1/status`)).json();
  if (status.needs_setup) {
    const setup = await req.post(`${BASE}/api/v1/setup`, { data: { username: ADMIN_USER, password: ADMIN_PASS } });
    assert.equal(setup.status(), 201, "setup");
  } else {
    const login = await req.post(`${BASE}/api/v1/login`, { data: { username: ADMIN_USER, password: ADMIN_PASS } });
    assert.equal(login.status(), 200, "login");
  }

  const upload = await req.post(`${BASE}/api/v1/admin/games/upload`, {
    multipart: {
      file: {
        name: "gamedev-the-beginning.tar",
        mimeType: "application/x-tar",
        buffer: tarBuffer,
      },
    },
  });
  assert.equal(upload.status(), 202, `archive upload accepted: ${await upload.text()}`);
  const startedJob = (await upload.json()).job;
  assert.ok(startedJob?.id, "upload job id");
  assert.equal(startedJob.status, "converting", "upload job starts converting");
  assert.equal(startedJob.filename, "gamedev-the-beginning.tar", "upload job filename");

  const deadline = Date.now() + 90000;
  let job = null;
  while (Date.now() < deadline) {
    const poll = await req.get(`${BASE}/api/v1/admin/games/upload/${startedJob.id}`);
    assert.equal(poll.status(), 200, "upload job poll");
    job = (await poll.json()).job;
    if (job && job.status !== "converting") break;
    await sleep(150);
  }
  assert.ok(job, "upload job finished");
  console.log(
    "[upload] job:",
    JSON.stringify({
      status: job.status,
      files: `${job.processed_files}/${job.total_files}`,
      stored_bytes: job.stored_bytes,
      game_id: job.game_id,
      game_name: job.game_name,
    })
  );
  assert.equal(job.status, "done", `upload job done: ${job.error || ""}`);
  assert.ok(job.game_id > 0, "upload job created a game");
  assert.equal(job.game_name, "GameDev: The Beginning", "upload job detected real game metadata");
  assert.equal(job.total_files, fileCount, "upload job converted every real tar file");
  assert.equal(job.processed_files, job.total_files, "upload job processed all converted files");
  assert.ok(job.stored_bytes > 0, "upload job stored bytes");
  assert.ok(job.finished_at > 0, "upload job finished_at");
  assert.equal(job.error || "", "", "upload job has no error");

  const games = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
  assert.equal(games.length, 1, "uploaded game is registered");
  const game = games[0];
  assert.equal(game.id, job.game_id, "registered game matches job");
  assert.equal(game.engine, "mv", "uploaded game detected as MV");
  assert.equal(game.storage_kind, "pack", "uploaded game stored as pack");
  assert.equal(game.name, "GameDev: The Beginning", "uploaded game name");
  assert.equal(game.title, "GameDev: The Beginning", "uploaded game title");
  assert.equal(game.version, "1.0.0", "uploaded game version");
  const packFiles = fs.readdirSync(path.join(dataDir, "packs")).filter((f) => f.endsWith(".rmopk"));
  assert.equal(packFiles.length, 1, `one pack generated, got ${packFiles.join(",")}`);
  assert.ok(fs.statSync(path.join(dataDir, "packs", packFiles[0])).size > 0, "generated pack is non-empty");
  assert.equal(
    crypto
      .createHash("sha256")
      .update(fs.readFileSync(path.join(sourceDir, "index.html")))
      .digest("hex"),
    originalIndexHash,
    "original source directory untouched"
  );

  const audit = await req.get(`${BASE}/api/v1/admin/audit?limit=50`);
  assert.equal(audit.status(), 200, "audit log readable");
  const logs = (await audit.json()).logs || [];
  assert.ok(
    logs.some((entry) => entry.action === "game_upload_archive" && String(entry.detail || "").includes("GameDev: The Beginning")),
    "upload audit log recorded"
  );

  const launch = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
  assert.equal(launch.status(), 303, "uploaded game launch status");
  const location = launch.headers()["location"];
  assert.ok(location, "uploaded game launch location");
  const page = await context.newPage();
  const events = watchPage(page);
  try {
    await page.goto(new URL(location, BASE).href, { waitUntil: "domcontentloaded" });
    await page.waitForFunction(
      () => {
        if (!window.__RMO__ || typeof SceneManager === "undefined" || typeof DataManager === "undefined") return false;
        if (typeof $dataSystem === "undefined" || !$dataSystem) return false;
        if (typeof Input === "undefined" || !Input._currentState || typeof StorageManager === "undefined") return false;
        if (typeof StorageManager.save !== "function") return false;
        return SceneManager._scene?.constructor?.name === "Scene_Title";
      },
      null,
      { timeout: 40000 }
    );
    await page.waitForTimeout(400);
    const title = await page.evaluate(() => ({
      scene: SceneManager._scene?.constructor?.name,
      plugins: typeof $plugins !== "undefined" ? $plugins.filter((p) => p && p.status).length : 0,
      startMapId: $dataSystem.startMapId,
      canvas: [...document.querySelectorAll("canvas")].map((c) => ({ w: c.width, h: c.height })),
    }));
    console.log("[upload] title:", JSON.stringify(title));
    assert.equal(title.scene, "Scene_Title", "uploaded game reached title");
    assert.ok(title.plugins > 0, "uploaded game plugins loaded");
    assert.ok(title.startMapId > 0, "uploaded game start map loaded");
    assert.ok(
      title.canvas.some((c) => c.w > 0 && c.h > 0),
      "uploaded game title canvas has a size"
    );
    const started = await page.evaluate(() => {
      try {
        const scene = SceneManager._scene;
        if (scene && scene._pressStart) scene._pressStart = false;
        if (scene && scene._commandWindow) {
          try {
            scene._commandWindow.open();
            scene._commandWindow.activate();
          } catch {
            /* ignore */
          }
        }
        if (scene && typeof scene.commandNewGame === "function") scene.commandNewGame();
        else {
          DataManager.setupNewGame();
          SceneManager.goto(Scene_Map);
        }
        return { ok: true };
      } catch (e) {
        return { ok: false, error: String((e && e.stack) || e) };
      }
    });
    assert.ok(started.ok, `uploaded game start new game: ${started.error || ""}`);
    await page.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Map", null, { timeout: 20000 });
    await page.waitForTimeout(1200);
    const map = await page.evaluate(() => ({
      scene: SceneManager._scene?.constructor?.name,
      mapId: typeof $gameMap !== "undefined" && $gameMap ? $gameMap.mapId() : 0,
      tiles: $dataMap?.data?.length || 0,
      party: typeof $gameParty !== "undefined" ? $gameParty.members().map((m) => m.name()) : [],
      spriteset: SceneManager._scene?.children?.some((c) => c?.constructor?.name === "Spriteset_Map") || false,
    }));
    console.log("[upload] map:", JSON.stringify({ mapId: map.mapId, party: map.party }));
    assert.equal(map.scene, "Scene_Map", "uploaded game reached map");
    assert.equal(map.mapId, title.startMapId, "uploaded game map id equals startMapId");
    assert.ok(map.tiles > 0, "uploaded game map tiles loaded");
    assert.ok(map.party.length > 0, "uploaded game party initialized");
    assert.ok(map.spriteset, "uploaded game map spriteset created");
    assert.deepEqual(events.pageErrors, [], "uploaded game no page errors");
    assert.deepEqual(events.consoleErrors, [], "uploaded game no console errors");
    assert.deepEqual(events.requestFailures, [], "uploaded game no failed asset requests");
    const eventRes = await req.get(`${BASE}/api/v1/admin/games/${game.id}/events?limit=200`);
    assert.equal(eventRes.status(), 200, "uploaded game diagnostics endpoint");
    const errors = ((await eventRes.json()).events || []).filter((e) => e.level === "error");
    assert.equal(errors.length, 0, "uploaded game runtime diagnostics reported no errors");
  } finally {
    await page.close().catch(() => {});
  }

  console.log("\nREAL GAME UPLOAD CHECKS PASSED");
  await context.close();
  await browser.close();
  browser = null;
} catch (err) {
  console.error("[upload] FAILED:", err.message || err);
  if (fs.existsSync(logFile)) console.error("[upload] server log tail:\n" + fs.readFileSync(logFile, "utf8").slice(-4000));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close().catch(() => {});
  await stopServer(child);
  fs.rmSync(tmpRoot, { recursive: true, force: true });
}
