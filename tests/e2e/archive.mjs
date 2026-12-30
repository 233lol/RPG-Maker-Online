// Real-game archive regression: packs the cached real MV/MZ games into `.rmopk`
// files with the `rmo pack` CLI, starts an isolated server whose library root
// contains only those packs, registers them through the manager scan API, and
// verifies both games boot to their title screen (with audio) and start a new
// game map while served from the packed archive.
//
// Env: RMO_BIN, RMO_BROWSER, RMO_HEADLESS, RMO_TEST_GAMES_DIR,
//      RMO_ARCHIVE_PORT (default 18097).
import { spawn, spawnSync } from "node:child_process";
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
const port = Number(process.env.RMO_ARCHIVE_PORT || 18097);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";
const IGNORED_CONSOLE_ERRORS = [/Permissions policy violation: unload is not allowed/i];

function fail(msg) {
  console.error(`[archive] ${msg}`);
  process.exit(1);
}

if (!fs.existsSync(bin)) fail(`server binary not found: ${bin} (build it first or set RMO_BIN)`);
for (const id of ["gamedev-the-beginning", "hitori"]) {
  if (!fs.existsSync(path.join(gamesDir, id, "index.html"))) {
    fail(`missing ${id} in ${gamesDir}; run: node scripts/fetch-test-games.mjs`);
  }
}

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-real-archive-"));
const packDir = path.join(tmpRoot, "packs");
const dataDir = path.join(tmpRoot, "data");
fs.mkdirSync(packDir, { recursive: true });
const logFile = path.join(tmpRoot, "server.log");

function packGame(id) {
  const src = path.join(gamesDir, id);
  const out = path.join(packDir, `${id}.rmopk`);
  const res = spawnSync(bin, ["pack", "-src", src, "-out", out], {
    cwd: repoRoot,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  });
  if (res.error) throw res.error;
  if (res.status !== 0) {
    throw new Error(`rmo pack failed for ${id} (${res.status}): ${res.stderr || res.stdout}`);
  }
  const size = fs.statSync(out).size;
  console.log(`[archive] packed ${id}: ${(size / 1024 / 1024).toFixed(1)} MiB`);
  return out;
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

async function checkGame(req, context, game) {
  const label = `${game.engine}:${game.name}`;
  console.log(`\n[archive ${game.engine}] ${game.name} (${game.storage_kind})`);
  assert.equal(game.storage_kind, "pack", `${label} registered as pack storage`);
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
    await page.waitForTimeout(500);

    const title = await page.evaluate(() => ({
      scene: SceneManager._scene?.constructor?.name,
      activePlugins: typeof $plugins !== "undefined" ? $plugins.filter((p) => p && p.status).length : 0,
      startMapId: $dataSystem.startMapId,
      canvas: [...document.querySelectorAll("canvas")].map((c) => ({ w: c.width, h: c.height })),
    }));
    console.log("  title:", JSON.stringify(title));
    assert.equal(title.scene, "Scene_Title", `${label} reached title scene`);
    assert.ok(title.activePlugins > 0, `${label} plugins loaded from pack`);
    assert.ok(title.startMapId > 0, `${label} start map from pack`);
    assert.ok(
      title.canvas.some((c) => c.w > 0 && c.h > 0),
      `${label} title canvas has a size`
    );

    const box = await page.locator("canvas").first().boundingBox();
    assert.ok(box && box.width > 0 && box.height > 0, `${label} title canvas is clickable`);
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    const audioReady = await page
      .waitForFunction(
        () => {
          if (typeof AudioManager === "undefined" || !AudioManager._currentBgm) return false;
          const buf = AudioManager._bgmBuffer;
          if (!buf) return false;
          return typeof buf.isPlaying === "function" ? buf.isPlaying() : true;
        },
        null,
        { timeout: 15000 }
      )
      .then(() => true)
      .catch(() => false);
    const audio = await page.evaluate(() => {
      const buf = typeof AudioManager !== "undefined" ? AudioManager._bgmBuffer : null;
      return {
        bgm: typeof AudioManager !== "undefined" ? AudioManager._currentBgm?.name || null : null,
        playing: !!buf && (typeof buf.isPlaying === "function" ? !!buf.isPlaying() : true),
      };
    });
    console.log("  audio:", JSON.stringify(audio));
    assert.ok(audioReady && audio.bgm && audio.playing, `${label} title BGM loaded from pack`);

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
    await page.waitForTimeout(1500);
    const map = await page.evaluate(() => {
      const mapId = typeof $gameMap !== "undefined" && $gameMap ? $gameMap.mapId() : 0;
      return {
        scene: SceneManager._scene?.constructor?.name,
        mapId,
        mapName: $dataMapInfos?.[mapId]?.name || "",
        tiles: $dataMap?.data?.length || 0,
        party: typeof $gameParty !== "undefined" ? $gameParty.members().map((m) => m.name()) : [],
        spriteset: SceneManager._scene?.children?.some((c) => c?.constructor?.name === "Spriteset_Map") || false,
        overlay: ["errorPrinter", "errorName", "errorMessage", "errorTrace"]
          .map((id) => document.getElementById(id)?.textContent?.trim() || "")
          .filter(Boolean)
          .join(" | "),
      };
    });
    console.log("  map:", JSON.stringify({ mapId: map.mapId, mapName: map.mapName, party: map.party }));
    assert.equal(map.scene, "Scene_Map", `${label} reached map scene from pack`);
    assert.equal(map.mapId, title.startMapId, `${label} map id equals startMapId`);
    assert.ok(map.tiles > 0, `${label} map tiles loaded from pack`);
    assert.ok(map.party.length > 0, `${label} new game party initialized`);
    assert.ok(map.spriteset, `${label} map spriteset created`);
    assert.equal(map.overlay, "", `${label} no error overlay`);

    const eventsRes = await req.get(`${BASE}/api/v1/admin/games/${game.id}/events?limit=200`);
    assert.equal(eventsRes.status(), 200, `${label} diagnostics events endpoint`);
    const errors = ((await eventsRes.json()).events || []).filter((e) => e.level === "error");
    assert.equal(errors.length, 0, `${label} runtime diagnostics reported no errors: ${JSON.stringify(errors.slice(0, 3))}`);
    assert.deepEqual(events.pageErrors, [], `${label} no page errors`);
    assert.deepEqual(events.consoleErrors, [], `${label} no console errors`);
    assert.deepEqual(events.requestFailures, [], `${label} no failed asset requests`);

    // Exercise one ranged media request from the archive (HTML video).
    if (game.engine === "mv") {
      const media = await page.evaluate(async () => {
        const res = await fetch("/movies/Door1.webm", { headers: { Range: "bytes=0-1023" } });
        return { status: res.status, length: (await res.arrayBuffer()).byteLength };
      });
      assert.equal(media.status, 206, "pack serves media range requests");
      assert.equal(media.length, 1024, "pack media range length");
      console.log("  range read: 206 bytes=0-1023 OK");
    }
  } finally {
    await page.close().catch(() => {});
  }
}

let child = null;
let browser = null;
try {
  packGame("gamedev-the-beginning");
  packGame("hitori");

  const logFd = fs.openSync(logFile, "a");
  child = spawn(bin, ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", packDir, "-backup-hours", "0"], {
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
  const scan = await req.post(`${BASE}/api/v1/admin/scan`, { data: { path: packDir } });
  assert.equal(scan.status(), 200, "scan packs");
  const candidates = (await scan.json()).candidates || [];
  assert.equal(candidates.length, 2, `scan found two rmopk games, got ${candidates.length}`);
  const register = await req.post(`${BASE}/api/v1/admin/games`, { data: { paths: candidates.map((c) => c.path) } });
  assert.equal(register.status(), 200, "register packs");
  const registered = (await register.json()).added || [];
  assert.equal(registered.length, 2, "registered both pack games");
  const games = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "registered packs contain one MV and one MZ game");
  for (const game of [mv, mz]) await checkGame(req, context, game);
  await context.close();
  await browser.close();
  browser = null;
  console.log("\nREAL GAME ARCHIVE CHECKS PASSED");
} catch (err) {
  console.error("[archive] FAILED:", err.message || err);
  if (fs.existsSync(logFile)) console.error("[archive] server log tail:\n" + fs.readFileSync(logFile, "utf8").slice(-4000));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close().catch(() => {});
  await stopServer(child);
  fs.rmSync(tmpRoot, { recursive: true, force: true });
}
