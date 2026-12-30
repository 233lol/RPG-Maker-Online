// Real-game browser performance regression: uses the cached real MV/MZ games,
// starts a fresh server, and measures browser-observed timings for manager API,
// cold game title loading, warm asset fetches (including encrypted MZ assets),
// and save-sync round trips.
//
//   node tests/e2e/perf-real-games.mjs
// Env: RMO_BIN, RMO_BROWSER, RMO_HEADLESS, RMO_TEST_GAMES_DIR,
//      RMO_PERF_SAMPLES (default 5), RMO_PERF_BUDGET_SCALE (default 1),
//      RMO_PERF_JSON=1, RMO_PERF_REAL_PORT (default 18093).
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { apiLogin, launchBrowser } from "./common.mjs";
import { waitForServer } from "./process.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const bin = process.env.RMO_BIN || path.join(repoRoot, process.platform === "win32" ? "rmo.exe" : "rmo");
const gamesDir = path.resolve(process.env.RMO_TEST_GAMES_DIR || path.join(repoRoot, "test-games"));
const port = Number(process.env.RMO_PERF_REAL_PORT || 18093);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";
const jsonOutput = process.env.RMO_PERF_JSON === "1" || process.argv.includes("--json");

function positiveNumber(raw, fallback) {
  const value = Number(raw);
  return Number.isFinite(value) && value > 0 ? value : fallback;
}

const SAMPLES = Math.max(1, Math.floor(positiveNumber(process.env.RMO_PERF_SAMPLES, 5)));
const BUDGET_SCALE = positiveNumber(process.env.RMO_PERF_BUDGET_SCALE, 1);

function pad(value, width, align = "left") {
  const text = String(value);
  if (text.length >= width) return text;
  return align === "right" ? text.padStart(width) : text.padEnd(width);
}
function truncateDisplay(text, width) {
  return text.length <= width ? text : text.slice(0, width - 1) + "…";
}
function formatMs(value) {
  if (!Number.isFinite(value)) return "-";
  if (value >= 1000) return `${(value / 1000).toFixed(2)} s`;
  if (value >= 100) return `${value.toFixed(0)} ms`;
  return `${value.toFixed(1)} ms`;
}
function formatBytes(value) {
  if (!Number.isFinite(value)) return "-";
  if (value >= 1024 * 1024) return `${(value / 1024 / 1024).toFixed(2)} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${value.toFixed(0)} B`;
}
function median(values) {
  if (!values.length) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}
function percentile(values, p) {
  if (!values.length) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const idx = Math.min(sorted.length - 1, Math.ceil((p / 100) * sorted.length) - 1);
  return sorted[Math.max(0, idx)];
}

function fail(msg) {
  console.error(`[perf-real] ${msg}`);
  process.exit(1);
}

async function installScenePerfHarness(page) {
  await page.evaluate(() => {
    const perf = {
      sceneStarted(scene = SceneManager._scene) {
        if (!scene) return false;
        if (typeof scene.isStarted === "function") return scene.isStarted();
        return !!(SceneManager.isCurrentSceneStarted && SceneManager.isCurrentSceneStarted());
      },
      mapReady(mapId) {
        const scene = SceneManager._scene;
        if (!scene || scene.constructor?.name !== "Scene_Map") return false;
        if (!this.sceneStarted(scene)) return false;
        if (!$gameMap || typeof $gameMap.mapId !== "function" || $gameMap.mapId() !== mapId) return false;
        if (!$dataMap || !Array.isArray($dataMap.data) || $dataMap.data.length === 0) return false;
        return !!scene._spriteset || (scene.children || []).some((c) => c?.constructor?.name === "Spriteset_Map");
      },
      mapIdle(mapId) {
        if (!this.mapReady(mapId)) return false;
        const scene = SceneManager._scene;
        return typeof scene.isBusy === "function" ? !scene.isBusy() : true;
      },
      sceneReady(name) {
        const scene = SceneManager._scene;
        if (!scene || scene.constructor?.name !== name) return false;
        if (!this.sceneStarted(scene)) return false;
        return (scene.children?.length || 0) > 0;
      },
      waitUntil(predicate, timeoutMs, label) {
        return new Promise((resolve, reject) => {
          const deadline = performance.now() + timeoutMs;
          let done = false;
          const step = () => {
            if (done) return;
            let ok;
            try {
              ok = !!predicate();
            } catch (error) {
              done = true;
              reject(error);
              return;
            }
            if (ok) {
              requestAnimationFrame(() => {
                if (done) return;
                done = true;
                resolve(performance.now());
              });
              return;
            }
            if (performance.now() >= deadline) {
              done = true;
              reject(new Error(`${label || "wait"} timeout after ${timeoutMs}ms`));
              return;
            }
            requestAnimationFrame(step);
          };
          requestAnimationFrame(step);
        });
      },
    };
    window.__rmoPerf = perf;
  });
}

async function errorOverlayText(page) {
  return page.evaluate(() => {
    const ids = ["errorPrinter", "errorName", "errorMessage", "errorTrace"];
    return ids
      .map((id) => document.getElementById(id)?.textContent?.trim() || "")
      .filter(Boolean)
      .join(" | ");
  });
}

async function assertNoErrorOverlay(page, label) {
  const overlay = await errorOverlayText(page);
  if (overlay) throw new Error(`${label} error overlay: ${overlay}`);
}

for (const id of ["gamedev-the-beginning", "hitori"]) {
  if (!fs.existsSync(path.join(gamesDir, id, "index.html"))) {
    fail(`missing ${id} in ${gamesDir}; run: node scripts/fetch-test-games.mjs`);
  }
}
if (!fs.existsSync(bin)) fail(`server binary not found: ${bin} (set RMO_BIN)`);

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-perf-real-"));
const dataDir = path.join(tmp, "data");
let child = null;
let browser = null;
let logs = "";

function startServer() {
  child = spawn(bin, ["-addr", `127.0.0.1:${port}`, "-data", dataDir, "-library-roots", gamesDir, "-backup-hours", "0"], {
    cwd: repoRoot,
    stdio: ["ignore", "pipe", "pipe"],
  });
  child.stdout.on("data", (d) => (logs += d));
  child.stderr.on("data", (d) => (logs += d));
}

async function stopServer() {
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

async function expectStatus(res, expected, label) {
  const code = typeof res.status === "function" ? res.status() : res.status;
  if (code !== expected) throw new Error(`${label} failed (${code}): ${await res.text()}`);
}

async function registerGames(api) {
  const status = await (await api("/status")).json();
  if (status.needs_setup) {
    await expectStatus(await api("/setup", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } }), 201, "setup");
  } else {
    await expectStatus(await api("/login", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } }), 200, "login");
  }
  const scan = await api("/admin/scan", { method: "POST", body: { path: gamesDir } });
  await expectStatus(scan, 200, "scan");
  const candidates = (await scan.json()).candidates || [];
  const register = await api("/admin/games", { method: "POST", body: { paths: candidates.map((c) => c.path) } });
  await expectStatus(register, 200, "register");
  const games = (await (await api("/games")).json()).games || [];
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  if (!mv || !mz) throw new Error("expected one MV and one MZ game");
  return { mv, mz };
}

function makeResult({ id, component, title, samples, budgetMs, details = "" }) {
  const budget = budgetMs * BUDGET_SCALE;
  const med = median(samples);
  const p95 = percentile(samples, 95);
  const failures = [];
  if (!samples.length || samples.some((v) => !Number.isFinite(v))) failures.push("missing samples");
  if (med > budget) failures.push(`median ${formatMs(med)} > budget ${formatMs(budget)}`);
  return {
    id,
    component,
    title,
    samples: samples.length,
    medianMs: med,
    p95Ms: p95,
    minMs: samples.length ? Math.min(...samples) : 0,
    maxMs: samples.length ? Math.max(...samples) : 0,
    budgetMs: budget,
    details,
    passed: failures.length === 0,
    error: failures.join("; "),
  };
}

async function launchToTitle(context, req, game) {
  const launch = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
  await expectStatus(launch, 303, `launch ${game.engine}`);
  const url = launch.headers()["location"];
  const page = await context.newPage();
  page.on("dialog", (d) => d.accept().catch(() => {}));
  const started = performance.now();
  await page.goto(url, { waitUntil: "domcontentloaded", timeout: 60000 });
  const domMs = performance.now() - started;
  await page.waitForFunction(
    () => {
      if (!window.__RMO__ || typeof SceneManager === "undefined" || typeof $dataSystem === "undefined" || !$dataSystem) return false;
      return SceneManager._scene?.constructor?.name === "Scene_Title";
    },
    null,
    { timeout: 60000 }
  );
  const readyMs = performance.now() - started;
  const nav = await page.evaluate(() => {
    const nav = performance.getEntriesByType("navigation")[0];
    const resources = performance.getEntriesByType("resource");
    const boot = resources.find((r) => (r.name || "").includes("/_rmo/boot.js"));
    return {
      domContentLoadedMs: nav?.domContentLoadedEventEnd || 0,
      loadMs: nav?.loadEventEnd || 0,
      resources: resources.length,
      transferBytes: resources.reduce((n, r) => n + (r.transferSize || 0), 0),
      decodedBytes: resources.reduce((n, r) => n + (r.decodedBodySize || 0), 0),
      bootBytes: boot ? boot.transferSize || 0 : 0,
      bootMs: boot ? boot.duration || 0 : 0,
    };
  });
  return { page, domMs, readyMs, nav };
}

async function main() {
  startServer();
  await waitForServer(BASE, child);
  const api = makeApiClient(BASE);
  const { mv, mz } = await registerGames(api);

  browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const results = [];

  // ---------- Manager API from a real browser page ----------
  {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const req = context.request;
    await apiLogin(req, { base: BASE });
    const page = await context.newPage();
    await page.goto(`${BASE}/library`, { waitUntil: "networkidle" });
    const samples = await page.evaluate(async (count) => {
      const times = [];
      for (let i = 0; i < count + 2; i++) {
        const t0 = performance.now();
        const res = await fetch("/api/v1/games", { cache: "no-store" });
        await res.arrayBuffer();
        const ms = performance.now() - t0;
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        if (i >= 2) times.push(ms);
      }
      return times;
    }, SAMPLES);
    results.push(
      makeResult({
        id: "manager-api-games",
        component: "管理端 API",
        title: "浏览器 fetch /api/v1/games（热）",
        samples,
        budgetMs: 1000,
      })
    );
    await context.close();
  }

  // ---------- Cold title load + asset fetch + save sync for both real games ----------
  const gameSessions = {};
  {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const req = context.request;
    await apiLogin(req, { base: BASE });
    for (const game of [mv, mz]) {
      console.log(`[perf-real] loading ${game.engine.toUpperCase()}: ${game.name}`);
      const session = await launchToTitle(context, req, game);
      gameSessions[game.engine] = { game, ...session };
      results.push(
        makeResult({
          id: `title-${game.engine}`,
          component: `真实游戏 ${game.engine.toUpperCase()}`,
          title: `${game.name} 冷启动到标题`,
          samples: [session.readyMs],
          budgetMs: game.engine === "mv" ? 12000 : 30000,
          details: `DOMContentLoaded ${formatMs(session.domMs)}；资源 ${session.nav.resources} 个；传输 ${formatBytes(session.nav.transferBytes)} / 解码 ${formatBytes(session.nav.decodedBytes)}；boot.js ${formatBytes(session.nav.bootBytes)}`,
        })
      );

      // Warm no-store fetch of a real image asset on the game origin.
      const assetPath = game.engine === "mv" ? "img/system/Window.png" : "img/system/Window.png_";
      const asset = await session.page.evaluate(
        async ({ url, count }) => {
          const times = [];
          let bytes = 0;
          for (let i = 0; i < count + 2; i++) {
            const t0 = performance.now();
            const res = await fetch(url, { cache: "no-store" });
            const body = await res.arrayBuffer();
            const ms = performance.now() - t0;
            if (!res.ok || body.byteLength <= 0) throw new Error(`${url}: HTTP ${res.status}, ${body.byteLength} bytes`);
            bytes = body.byteLength;
            if (i >= 2) times.push(ms);
          }
          return { times, bytes };
        },
        { url: assetPath, count: SAMPLES }
      );
      results.push(
        makeResult({
          id: `asset-${game.engine}`,
          component: `真实游戏 ${game.engine.toUpperCase()}`,
          title: `资源读取 ${assetPath}`,
          samples: asset.times,
          budgetMs: 1000,
          details: `${formatBytes(asset.bytes)}；${game.engine === "mz" ? "MZ 加密资源" : "MV 明文资源"}`,
        })
      );

      // Save sync round trip through the engine's own StorageManager / VFS.
      const save = await session.page.evaluate(
        async ({ engine, count }) => {
          const times = [];
          for (let i = 0; i < count + 2; i++) {
            const before = window.__RMO__.status().lastSyncedAt || 0;
            const t0 = performance.now();
            const payload = { marker: "perf-real", i, blob: "p".repeat(64 * 1024) };
            if (engine === "mv") {
              StorageManager.save(61 + i, JSON.stringify(payload));
            } else {
              await StorageManager.saveObject(`perf${i}`, payload);
            }
            await new Promise((resolve, reject) => {
              const deadline = Date.now() + 15000;
              const tick = () => {
                const s = window.__RMO__?.status();
                if (s && s.state === "synced" && s.pending === 0 && (s.lastSyncedAt || 0) > before) return resolve();
                if (Date.now() > deadline) return reject(new Error(`save ${i} did not sync`));
                setTimeout(tick, 20);
              };
              tick();
            });
            const ms = performance.now() - t0;
            if (i >= 2) times.push(ms);
          }
          return times;
        },
        { engine: game.engine, count: SAMPLES }
      );
      results.push(
        makeResult({
          id: `save-${game.engine}`,
          component: `真实游戏 ${game.engine.toUpperCase()}`,
          title: "真实引擎存档写入 → 云端同步",
          samples: save,
          budgetMs: 3000,
          details: "64 KiB 存档；含本地 VFS 写入与服务器确认",
        })
      );

      // ---------- Scene loading: new game, map transfer and menu/save/load scenes ----------
      await installScenePerfHarness(session.page);
      await session.page.waitForTimeout(300);

      const newGame = await session.page.evaluate(async () => {
        const perf = window.__rmoPerf;
        const scene = SceneManager._scene;
        if (scene && scene._pressStart) scene._pressStart = false;
        if (scene && scene._commandWindow) {
          try {
            scene._commandWindow.open();
            scene._commandWindow.activate();
          } catch {
            // ignore plugin-specific title windows
          }
        }
        const startMapId = $dataSystem.startMapId;
        const t0 = performance.now();
        if (scene && typeof scene.commandNewGame === "function") scene.commandNewGame();
        else {
          DataManager.setupNewGame();
          SceneManager.goto(Scene_Map);
        }
        await perf.waitUntil(() => perf.mapReady(startMapId), 30000, "new game map");
        const ms = performance.now() - t0;
        return {
          ms,
          mapId: $gameMap.mapId(),
          mapName: $dataMapInfos?.[$gameMap.mapId()]?.name || "",
        };
      });
      await assertNoErrorOverlay(session.page, `${game.engine} new game`);
      results.push(
        makeResult({
          id: `newgame-${game.engine}`,
          component: `真实游戏 ${game.engine.toUpperCase()}`,
          title: "标题 → 新游戏地图场景就绪",
          samples: [newGame.ms],
          budgetMs: game.engine === "mv" ? 8000 : 15000,
          details: `目标地图 ${newGame.mapName} (#${newGame.mapId})；含标题淡出与地图/图块资源加载`,
        })
      );
      await session.page.waitForTimeout(1800);

      const mapTargets = await session.page.evaluate(() => {
        const current = $gameMap.mapId();
        const targets = [];
        for (let i = 1; i < $dataMapInfos.length; i++) {
          const info = $dataMapInfos[i];
          if (!info || !info.name || i === current) continue;
          if (/(end\s*screen|credit|game\s*over|title|control)/i.test(info.name)) continue;
          targets.push({ id: i, name: info.name });
        }
        return targets;
      });
      if (mapTargets.length === 0) {
        throw new Error(`${game.engine} has no target map for scene loading test`);
      }
      const mapPlan = [];
      for (let i = 0; i < SAMPLES; i++) mapPlan.push(mapTargets[i % mapTargets.length]);
      const mapSamples = [];
      const mapDetails = [];
      for (const target of mapPlan) {
        const moved = await session.page.evaluate(
          async ({ targetId }) => {
            const perf = window.__rmoPerf;
            const t0 = performance.now();
            $gamePlayer.reserveTransfer(targetId, 1, 1, 2, 2);
            await perf.waitUntil(() => perf.mapReady(targetId), 20000, `map ${targetId}`);
            const ms = performance.now() - t0;
            const mapId = $gameMap.mapId();
            return {
              ms,
              mapId,
              mapName: $dataMapInfos?.[mapId]?.name || "",
              width: $dataMap?.width || 0,
              height: $dataMap?.height || 0,
              events: $dataMap?.events?.length || 0,
            };
          },
          { targetId: target.id }
        );
        await assertNoErrorOverlay(session.page, `${game.engine} map transfer ${target.id}`);
        mapDetails.push(`${moved.mapName} (#${moved.mapId}, ${moved.width}×${moved.height}, 事件 ${moved.events})`);
        mapSamples.push(moved.ms);
        // Wait for the map scene to settle outside the measured window.
        await session.page.evaluate(async (mapId) => {
          await window.__rmoPerf.waitUntil(() => window.__rmoPerf.mapIdle(mapId), 15000, `map ${mapId} idle`);
        }, target.id);
        // Let MZ autosave / cloud sync settle outside the measured window.
        await session.page.waitForTimeout(200);
        await session.page
          .waitForFunction(
            () => {
              const s = window.__RMO__?.status();
              return !s || (s.state === "synced" && s.pending === 0);
            },
            null,
            { timeout: 15000 }
          )
          .catch(() => {});
      }
      results.push(
        makeResult({
          id: `map-${game.engine}`,
          component: `真实游戏 ${game.engine.toUpperCase()}`,
          title: "地图切换场景就绪（无淡入淡出）",
          samples: mapSamples,
          budgetMs: 5000,
          details: `目标地图：${mapDetails.join("；")}`,
        })
      );

      for (const sceneName of ["Scene_Menu", "Scene_Save", "Scene_Load"]) {
        const samples = await session.page.evaluate(
          async ({ name, count }) => {
            const perf = window.__rmoPerf;
            const Ctor = window[name];
            if (typeof Ctor !== "function") throw new Error(`missing ${name}`);
            if (!$gameMap) throw new Error("no active game map");
            const times = [];
            for (let i = 0; i < count + 2; i++) {
              if (!$gameMap) throw new Error("no active game map");
              const mapId = $gameMap.mapId();
              if (!perf.mapIdle(mapId)) {
                await perf.waitUntil(() => perf.mapIdle(mapId), 15000, `${name} map idle`);
              }
              const t0 = performance.now();
              SceneManager.push(Ctor);
              await perf.waitUntil(() => perf.sceneReady(name), 10000, name);
              const ms = performance.now() - t0;
              if (i >= 2) times.push(ms);
              SceneManager.pop();
              await perf.waitUntil(() => perf.mapIdle(mapId), 15000, `${name} return to map`);
            }
            return times;
          },
          { name: sceneName, count: SAMPLES }
        );
        await assertNoErrorOverlay(session.page, `${game.engine} ${sceneName}`);
        results.push(
          makeResult({
            id: `${sceneName.toLowerCase()}-${game.engine}`,
            component: `真实游戏 ${game.engine.toUpperCase()}`,
            title: `${sceneName} 场景加载`,
            samples,
            budgetMs: 3000,
            details: "从地图打开并完成场景就绪；含插件定制场景初始化",
          })
        );
      }
      await session.page.waitForTimeout(200);
      await session.page
        .waitForFunction(
          () => {
            const s = window.__RMO__?.status();
            return !s || (s.state === "synced" && s.pending === 0);
          },
          null,
          { timeout: 15000 }
        )
        .catch(() => {});
    }
    await context.close();
  }

  const failed = results.filter((r) => !r.passed);
  const summary = {
    binary: bin,
    browser: browser.version(),
    samples: SAMPLES,
    budgetScale: BUDGET_SCALE,
    games: { mv: mv.name, mz: mz.name },
    results,
    passed: results.length - failed.length,
    failed: failed.map((r) => r.id),
  };
  if (jsonOutput) {
    console.log(JSON.stringify(summary, null, 2));
  } else {
    const columns = [
      ["组件", 16],
      ["用例", 40],
      ["中位", 10],
      ["p95", 10],
      ["预算", 10],
      ["结果", 6],
    ];
    console.log(columns.map(([name, width], i) => pad(name, width, i >= 2 && i <= 4 ? "right" : "left")).join(" "));
    console.log("-".repeat(columns.reduce((n, [, w]) => n + w + 1, 0)));
    for (const r of results) {
      console.log(
        [
          pad(truncateDisplay(r.component, 16), 16),
          pad(truncateDisplay(r.title, 40), 40),
          pad(formatMs(r.medianMs), 10, "right"),
          pad(formatMs(r.p95Ms), 10, "right"),
          pad(formatMs(r.budgetMs), 10, "right"),
          `  ${r.passed ? "PASS" : "FAIL"}`,
        ].join(" ")
      );
      if (r.details) console.log(`    ${r.details}`);
      if (r.error) console.log(`    ${r.error}`);
    }
    console.log("");
    console.log(
      "冷启动从新页面导航到 Scene_Title 就绪计时；资源读取、Scene_Menu/Save/Load 与存档同步先预热 2 次再采样；新游戏与地图切换走真实引擎场景流转，地图切换关闭淡入淡出并在下一项前等待地图空闲/自动存档同步完成。"
    );
    console.log(
      `结果：${results.length - failed.length}/${results.length} 通过` +
        (failed.length ? `，失败：${failed.map((r) => r.id).join(", ")}` : "")
    );
  }
  if (failed.length > 0) process.exitCode = 1;
}

try {
  await main();
} catch (error) {
  console.error("PERF REAL GAMES TEST FAILED:", error);
  if (logs) console.error(logs.slice(-4000));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close().catch(() => {});
  await stopServer();
  fs.rmSync(tmp, { recursive: true, force: true });
}
