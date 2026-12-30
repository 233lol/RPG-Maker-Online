// Real-game admin conversion regression: registers the cached real MV/MZ game
// directories, converts both to `.rmopk` through the admin pack job API,
// checks progress/output/sources/audit-facing state, runs the converted games
// from the generated packs, and switches the MV game back to its retained
// original directory source and then to the pack again.
//
// Env: RMO_BIN, RMO_BROWSER, RMO_HEADLESS, RMO_TEST_GAMES_DIR,
//      RMO_CONVERT_PORT (default 18098).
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
const port = Number(process.env.RMO_CONVERT_PORT || 18098);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";
const IGNORED_CONSOLE_ERRORS = [/Permissions policy violation: unload is not allowed/i];

function fail(msg) {
  console.error(`[convert] ${msg}`);
  process.exit(1);
}

if (!fs.existsSync(bin)) fail(`server binary not found: ${bin} (build it first or set RMO_BIN)`);
for (const id of ["gamedev-the-beginning", "hitori"]) {
  if (!fs.existsSync(path.join(gamesDir, id, "index.html"))) {
    fail(`missing ${id} in ${gamesDir}; run: node scripts/fetch-test-games.mjs`);
  }
}

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-real-convert-"));
const dataDir = path.join(tmpRoot, "data");
const logFile = path.join(tmpRoot, "server.log");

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

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function hashFile(file) {
  return crypto.createHash("sha256").update(fs.readFileSync(file)).digest("hex");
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

async function launchAndCheck(req, context, game, options = {}) {
  const label = options.label || `${game.engine}://${game.storage_kind}`;
  const launch = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
  assert.equal(launch.status(), 303, `${label} launch ticket status`);
  const location = launch.headers()["location"];
  assert.ok(location, `${label} launch redirect location`);
  const page = await context.newPage();
  const events = watchPage(page);
  try {
    await page.goto(location, { waitUntil: "domcontentloaded" });
    await page.waitForFunction(
      (engine) => {
        if (!window.__RMO__ || typeof SceneManager === "undefined" || typeof DataManager === "undefined") return false;
        if (typeof $dataSystem === "undefined" || !$dataSystem) return false;
        if (typeof Input === "undefined" || !Input._currentState || typeof StorageManager === "undefined") return false;
        if (engine === "mv" ? typeof StorageManager.save !== "function" : typeof StorageManager.saveObject !== "function") return false;
        return SceneManager._scene?.constructor?.name === "Scene_Title";
      },
      game.engine,
      { timeout: 40000 }
    );
    await page.waitForTimeout(400);
    const title = await page.evaluate(() => {
      const scene = SceneManager._scene?.constructor?.name;
      return {
        scene,
        plugins: typeof $plugins !== "undefined" ? $plugins.filter((p) => p && p.status).length : 0,
        startMapId: $dataSystem.startMapId,
        canvas: [...document.querySelectorAll("canvas")].map((c) => ({ w: c.width, h: c.height })),
      };
    });
    console.log(`  ${label} title:`, JSON.stringify(title));
    assert.equal(title.scene, "Scene_Title", `${label} reached title scene`);
    assert.ok(title.plugins > 0, `${label} plugins loaded`);
    assert.ok(title.startMapId > 0, `${label} start map loaded`);
    assert.ok(
      title.canvas.some((c) => c.w > 0 && c.h > 0),
      `${label} title canvas has a size`
    );
    assert.equal(
      await page.evaluate(() =>
        ["errorPrinter", "errorName", "errorMessage", "errorTrace"]
          .map((id) => document.getElementById(id)?.textContent?.trim() || "")
          .filter(Boolean)
          .join(" | ")
      ),
      "",
      `${label} no error overlay`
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
    assert.ok(started.ok, `${label} start new game: ${started.error || ""}`);
    await page.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Map", null, { timeout: 20000 });
    await page.waitForTimeout(1200);
    const map = await page.evaluate(() => {
      const mapId = typeof $gameMap !== "undefined" && $gameMap ? $gameMap.mapId() : 0;
      return {
        scene: SceneManager._scene?.constructor?.name,
        mapId,
        tiles: $dataMap?.data?.length || 0,
        party: typeof $gameParty !== "undefined" ? $gameParty.members().map((m) => m.name()) : [],
        spriteset: SceneManager._scene?.children?.some((c) => c?.constructor?.name === "Spriteset_Map") || false,
      };
    });
    console.log(`  ${label} map:`, JSON.stringify({ mapId: map.mapId, party: map.party }));
    assert.equal(map.scene, "Scene_Map", `${label} reached map scene`);
    assert.equal(map.mapId, title.startMapId, `${label} map id equals startMapId`);
    assert.ok(map.tiles > 0, `${label} map tiles loaded`);
    assert.ok(map.party.length > 0, `${label} party initialized`);
    assert.ok(map.spriteset, `${label} spriteset created`);

    assert.deepEqual(events.pageErrors, [], `${label} no page errors`);
    assert.deepEqual(events.consoleErrors, [], `${label} no console errors`);
    assert.deepEqual(events.requestFailures, [], `${label} no failed asset requests`);
  } finally {
    await page.close().catch(() => {});
  }
}

async function convertGame(req, game) {
  const label = `${game.engine}:${game.name}`;
  console.log(`\n[convert ${game.engine}] ${game.name}`);
  const started = await req.post(`${BASE}/api/v1/admin/games/${game.id}/pack`, { data: { compress: "auto" } });
  assert.equal(started.status(), 202, `${label} pack job accepted: ${await started.text()}`);
  const deadline = Date.now() + 90000;
  let job = null;
  while (Date.now() < deadline) {
    const poll = await req.get(`${BASE}/api/v1/admin/games/${game.id}/pack`);
    assert.equal(poll.status(), 200, `${label} pack job poll`);
    job = (await poll.json()).job;
    if (job && job.status !== "running") break;
    await sleep(150);
  }
  assert.ok(job, `${label} pack job finished`);
  console.log(
    "  job:",
    JSON.stringify({
      status: job.status,
      files: `${job.processed_files}/${job.total_files}`,
      stored_bytes: job.stored_bytes,
      output: path.basename(job.output_path || ""),
    })
  );
  assert.equal(job.status, "done", `${label} pack job done: ${job.error || ""}`);
  assert.ok(job.total_files > 0, `${label} pack job counted files`);
  assert.equal(job.processed_files, job.total_files, `${label} pack job processed all files`);
  assert.ok(job.stored_bytes > 0, `${label} pack job stored bytes`);
  assert.ok(job.output_path && fs.existsSync(job.output_path), `${label} output pack exists`);
  assert.ok(fs.statSync(job.output_path).size > 0, `${label} output pack is non-empty`);
  assert.ok(job.output_path.endsWith(".rmopk"), `${label} output has rmopk extension`);
  assert.ok(job.output_path.startsWith(path.join(dataDir, "packs")), `${label} output stored in default pack dir`);
  assert.ok(job.finished_at > 0, `${label} job has finished_at`);

  const games = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
  const converted = games.find((g) => g.id === game.id);
  assert.ok(converted, `${label} still listed after conversion`);
  assert.equal(converted.storage_kind, "pack", `${label} switched to pack storage`);

  const sourcesRes = await req.get(`${BASE}/api/v1/admin/games/${game.id}/sources`);
  assert.equal(sourcesRes.status(), 200, `${label} sources listed`);
  const sources = (await sourcesRes.json()).sources || [];
  const active = sources.find((s) => s.active);
  const retained = sources.find((s) => !s.active && s.storage_kind === "local");
  assert.ok(active && active.storage_kind === "pack", `${label} active source is the new pack`);
  assert.ok(retained, `${label} original directory source retained`);
  assert.equal(path.resolve(retained.root_path), path.resolve(game.rootPath), `${label} retained source points at original directory`);
  assert.ok(fs.existsSync(path.join(game.rootPath, "index.html")), `${label} original directory untouched`);
  assert.equal(hashFile(path.join(game.rootPath, "index.html")), game.indexHash, `${label} original index.html unchanged`);
  return { job, packSource: active, localSource: retained };
}

let child = null;
let browser = null;
try {
  const logFd = fs.openSync(logFile, "a");
  child = spawn(bin, ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", gamesDir, "-backup-hours", "0"], {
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
  const scanRes = await req.post(`${BASE}/api/v1/admin/scan`, { data: { path: gamesDir } });
  assert.equal(scanRes.status(), 200, "scan game directories");
  const candidates = (await scanRes.json()).candidates || [];
  assert.equal(candidates.length, 2, `scan found two real games, got ${candidates.length}`);
  const register = await req.post(`${BASE}/api/v1/admin/games`, { data: { paths: candidates.map((c) => c.path) } });
  assert.equal(register.status(), 200, "register directories");
  const added = (await register.json()).added || [];
  assert.equal(added.length, 2, "registered both directory games");
  const games = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
  for (const game of games) {
    const candidate = candidates.find((c) => c.engine === game.engine);
    game.rootPath = candidate?.path || added.find((g) => g.id === game.id)?.root_path;
    assert.ok(game.rootPath, `resolved root for ${game.engine}`);
    game.indexHash = hashFile(path.join(game.rootPath, "index.html"));
  }
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "registered games contain one MV and one MZ game");

  const mvSources = await convertGame(req, mv);
  const mzSources = await convertGame(req, mz);
  assert.ok(mvSources && mzSources);

  const jobsRes = await req.get(`${BASE}/api/v1/admin/pack/jobs`);
  assert.equal(jobsRes.status(), 200, "recent pack jobs listed");
  const jobs = (await jobsRes.json()).jobs || [];
  assert.ok(
    jobs.some((j) => j.game_id === mv.id && j.status === "done") && jobs.some((j) => j.game_id === mz.id && j.status === "done"),
    "recent pack jobs include both converted games"
  );

  console.log("\n[convert] running converted games from generated packs");
  const convertedGames = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
  for (const game of convertedGames) {
    await launchAndCheck(req, context, game, { label: `${game.engine}:pack` });
    const eventsRes = await req.get(`${BASE}/api/v1/admin/games/${game.id}/events?limit=200`);
    assert.equal(eventsRes.status(), 200, `${game.engine} diagnostics events endpoint`);
    const errors = ((await eventsRes.json()).events || []).filter((e) => e.level === "error");
    assert.equal(errors.length, 0, `${game.engine} runtime diagnostics reported no errors`);
  }

  // Switch MV back to its retained directory source and then to the pack again.
  console.log("\n[convert] switching MV storage source back and forth");
  let select = await req.post(`${BASE}/api/v1/admin/games/${mv.id}/sources/${mvSources.localSource.id}/select`);
  assert.equal(select.status(), 200, "select retained local source");
  let mvState = ((await (await req.get(`${BASE}/api/v1/games`)).json()).games || []).find((g) => g.id === mv.id);
  assert.equal(mvState.storage_kind, "local", "MV switched back to local directory");
  const localMv = { ...mv, storage_kind: "local" };
  await launchAndCheck(req, context, localMv, { label: "mv:local-again" });

  select = await req.post(`${BASE}/api/v1/admin/games/${mv.id}/sources/${mvSources.packSource.id}/select`);
  assert.equal(select.status(), 200, "select pack source again");
  mvState = ((await (await req.get(`${BASE}/api/v1/games`)).json()).games || []).find((g) => g.id === mv.id);
  assert.equal(mvState.storage_kind, "pack", "MV switched to pack again");

  const refreshed = await req.post(`${BASE}/api/v1/admin/games/${mv.id}/refresh`);
  assert.equal(refreshed.status(), 200, "refresh converted pack game");
  console.log("\nREAL GAME CONVERT CHECKS PASSED");
  await context.close();
  await browser.close();
  browser = null;
} catch (err) {
  console.error("[convert] FAILED:", err.message || err);
  if (fs.existsSync(logFile)) console.error("[convert] server log tail:\n" + fs.readFileSync(logFile, "utf8").slice(-4000));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close().catch(() => {});
  await stopServer(child);
  fs.rmSync(tmpRoot, { recursive: true, force: true });
}
