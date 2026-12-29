// 真实浏览器后端平台组件响应耗时测试。
//
// 与 Go 的 `go test -bench`（进程内 httptest）不同，这里启动真实服务进程，
// 用无头 Chromium 通过浏览器 fetch / 导航请求管理端 API、运行时 API、启动包、
// 静态资源和真实页面，读取 PerformanceResourceTiming 拆分首字节（TTFB）、
// 下载与总耗时，覆盖 gzip、ETag 304、缓存冷/热路径和服务端写路径。
//   RMO_BIN=./rmo node tests/e2e/perf-browser.mjs
// 可用环境变量：RMO_BROWSER、RMO_PERF_SAMPLES、RMO_PERF_BUDGET_SCALE、
// RMO_PERF_JSON=1、RMO_PERF_PORT。
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createFixtureGames } from "../fixtures/games.mjs";
import { launchBrowser } from "./common.mjs";
import { waitForServer } from "./process.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const bin = process.env.RMO_BIN || path.join(repoRoot, process.platform === "win32" ? "rmo.exe" : "rmo");
const port = Number(process.env.RMO_PERF_PORT || 18092);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";
const jsonOutput = process.env.RMO_PERF_JSON === "1" || process.argv.includes("--json");

function positiveNumber(raw, fallback) {
  const value = Number(raw);
  return Number.isFinite(value) && value > 0 ? value : fallback;
}

const SAMPLES = Math.max(1, Math.floor(positiveNumber(process.env.RMO_PERF_SAMPLES, 12)));
const BUDGET_SCALE = positiveNumber(process.env.RMO_PERF_BUDGET_SCALE, 1);
const SEED_USERS = 20;
const SEED_SAVES = 60;
const SEED_RUNTIME_SAVES = 5;
const SEED_REVISIONS = 12;
const SEED_SNAPSHOTS = 4;
const SEED_STORAGE_ENTRIES = 80;
const SEED_EVENTS = 200;
const SEED_ANNOUNCEMENTS = 6;

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-perf-browser-"));
const fixtures = createFixtureGames(path.join(tmp, "games"));
const dataDir = path.join(tmp, "data");

function writeFixtureAssets() {
  const mvWeb = path.join(fixtures.mvRoot, "www");
  const mzWeb = fixtures.mzRoot;

  // 约 512 KiB 可压缩 JSON 资源，用于测量 gzip 协商与 gzip 缓存热/冷路径。
  const events = [];
  for (let i = 0; i < 2048; i++) {
    events.push({
      id: i + 1,
      name: `Perf Event ${String(i).padStart(4, "0")}`,
      note: "deterministic fixture payload for browser response latency benchmark",
      trigger: i % 4,
      commands: [
        { code: 101, indent: 0, parameters: ["", i % 8, 0, i % 8] },
        { code: 401, indent: 0, parameters: [`Message ${i} — fixture`] },
      ],
    });
  }
  const mapJSON = JSON.stringify({ autoplayBgm: true, events }, null, 0);
  for (const web of [mvWeb, mzWeb]) {
    fs.mkdirSync(path.join(web, "data"), { recursive: true });
    fs.mkdirSync(path.join(web, "img"), { recursive: true });
    fs.writeFileSync(path.join(web, "data", "Map001.json"), mapJSON);
  }

  // 1 MiB 不可压缩二进制资源（PNG 不参与 gzip），用于测量流式静态读取。
  const binary = Buffer.alloc(1024 * 1024);
  let state = 0x12345678;
  for (let i = 0; i < binary.length; i++) {
    state ^= state << 13;
    state ^= state >>> 17;
    state ^= state << 5;
    binary[i] = state & 0xff;
  }
  for (const web of [mvWeb, mzWeb]) {
    fs.writeFileSync(path.join(web, "img", "scene.png"), binary);
  }
}

writeFixtureAssets();

let child = null;
let logs = "";

function startServer() {
  logs = "";
  const proc = spawn(
    bin,
    [
      "-addr",
      `127.0.0.1:${port}`,
      "-data",
      dataDir,
      "-library-roots",
      fixtures.root,
      "-backup-hours",
      "0",
      "-auto-snapshot-hours",
      "0",
      "-game-routing",
      "path",
      "-log-level",
      "error",
    ],
    { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] }
  );
  proc.stdout.on("data", (d) => (logs += d));
  proc.stderr.on("data", (d) => (logs += d));
  return proc;
}

async function stopServer() {
  const proc = child;
  child = null;
  if (!proc || proc.exitCode !== null) return;
  await new Promise((resolve) => {
    const timer = setTimeout(() => {
      proc.kill("SIGKILL");
      resolve();
    }, 5000);
    proc.once("exit", () => {
      clearTimeout(timer);
      resolve();
    });
    proc.kill("SIGTERM");
  });
}

async function restartServer() {
  await stopServer();
  child = startServer();
  await waitForServer(BASE, child, { timeoutMs: 20000 });
}

function formatMs(value) {
  if (value >= 100) return `${value.toFixed(0)} ms`;
  if (value >= 10) return `${value.toFixed(1)} ms`;
  if (value >= 1) return `${value.toFixed(2)} ms`;
  return `${value.toFixed(3)} ms`;
}

function charWidth(code) {
  return (code >= 0x1100 && code <= 0x115f) ||
    (code >= 0x2e80 && code <= 0xa4cf) ||
    (code >= 0xac00 && code <= 0xd7a3) ||
    (code >= 0xf900 && code <= 0xfaff) ||
    (code >= 0xfe10 && code <= 0xfe19) ||
    (code >= 0xfe30 && code <= 0xfe6f) ||
    (code >= 0xff00 && code <= 0xff60) ||
    (code >= 0xffe0 && code <= 0xffe6)
    ? 2
    : 1;
}

function displayWidth(text) {
  let width = 0;
  for (const ch of String(text)) width += charWidth(ch.codePointAt(0));
  return width;
}

function pad(text, width, align = "left") {
  const value = String(text);
  const fill = " ".repeat(Math.max(0, width - displayWidth(value)));
  return align === "right" ? `${fill}${value}` : `${value}${fill}`;
}

function truncateDisplay(text, maxWidth) {
  const value = String(text);
  if (displayWidth(value) <= maxWidth) return value;
  let out = "";
  let width = 0;
  for (const ch of value) {
    const w = charWidth(ch.codePointAt(0));
    if (width + w > maxWidth - 1) break;
    out += ch;
    width += w;
  }
  return `${out}…`;
}

function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "-";
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${Math.round(bytes)} B`;
}

function quantile(sorted, q) {
  if (sorted.length === 0) return 0;
  const pos = (sorted.length - 1) * q;
  const lo = Math.floor(pos);
  const hi = Math.ceil(pos);
  if (lo === hi) return sorted[lo];
  return sorted[lo] + (sorted[hi] - sorted[lo]) * (pos - lo);
}

function summarize(runs) {
  const okStatus = runs.filter((r) => r && !r.error);
  const pick = (key) => {
    const values = okStatus.map((r) => r[key]).filter((v) => typeof v === "number" && Number.isFinite(v));
    const sorted = values.slice().sort((a, b) => a - b);
    return {
      min: sorted[0] ?? null,
      median: quantile(sorted, 0.5),
      p95: quantile(sorted, 0.95),
      max: sorted[sorted.length - 1] ?? null,
    };
  };
  const ttfb = pick("ttfb");
  const total = pick("total");
  const download = pick("download");
  const decoded = pick("decodedBodySize");
  const encoded = pick("encodedBodySize");
  const transfer = pick("transferSize");
  const first = runs.find((r) => r && !r.error) || null;
  return {
    ttfb,
    total,
    download,
    decodedBytes: decoded.median,
    encodedBytes: encoded.median,
    transferBytes: transfer.median,
    encoding: first?.contentEncoding || "",
    status: first?.status ?? null,
    requestStatuses: [...new Set(runs.map((r) => r?.status ?? "err"))],
    timingSource: okStatus.every((r) => r.timingSource === "entry") ? "entry" : "mixed",
  };
}

async function seed(context, page) {
  const api = async (pathname, options = {}) => {
    const method = options.method || "GET";
    const headers = new Headers(options.headers || {});
    if (method !== "GET") headers.set("Origin", BASE);
    let body = options.body;
    if (body && typeof body === "object" && !(body instanceof FormData)) {
      headers.set("Content-Type", "application/json");
      body = JSON.stringify(body);
    }
    const target = /^https?:/i.test(pathname) ? pathname : BASE + pathname;
    const res = await context.request.fetch(target, {
      method,
      headers: Object.fromEntries(headers.entries()),
      data: body,
      ...(options.maxRedirects !== undefined ? { maxRedirects: options.maxRedirects } : {}),
    });
    const accepted = options.acceptStatuses || [];
    if (!res.ok() && !accepted.includes(res.status())) {
      throw new Error(`${method} ${pathname} -> ${res.status()} ${await res.text()}`);
    }
    return res;
  };

  let res = await api("/api/v1/status");
  const status = await res.json();
  if (!status.needs_setup) throw new Error("expected a fresh data directory");

  await api("/api/v1/setup", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } });
  await api("/api/v1/login", { method: "POST", body: { username: ADMIN_USER, password: ADMIN_PASS } });

  res = await api("/api/v1/admin/scan", { method: "POST", body: { path: fixtures.root } });
  const candidates = (await res.json()).candidates;
  if (!candidates || candidates.length !== 2) throw new Error(`expected 2 fixture games, got ${candidates?.length}`);
  res = await api("/api/v1/admin/games", { method: "POST", body: { paths: candidates.map((c) => c.path) } });
  const registered = await res.json();
  if (registered.added?.length !== 2) throw new Error(`expected 2 registered games, got ${registered.added?.length}`);

  res = await api("/api/v1/games");
  const games = (await res.json()).games;
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  if (!mv || !mz) throw new Error("fixture MV/MZ games were not registered");
  const adminId = (await (await api("/api/v1/me")).json()).user.id;

  // 用户、公告、评价与审计记录（管理端列表/事件流/概览的数据规模）。
  const usernames = [];
  for (let i = 1; i <= SEED_USERS; i++) {
    const username = `perfuser${String(i).padStart(2, "0")}`;
    await api("/api/v1/admin/users", { method: "POST", body: { username, password: "password123", role: "user" } });
    usernames.push(username);
  }
  for (let i = 1; i <= SEED_ANNOUNCEMENTS; i++) {
    await api("/api/v1/admin/announcements", {
      method: "POST",
      body: {
        title: `性能测试公告 ${i}`,
        body: `用于性能测试的第 ${i} 条公告内容，包含一段足够长的说明文字以模拟真实响应大小。`,
        level: i % 2 === 0 ? "info" : "warning",
        active: i <= 5,
      },
    });
  }
  await api(`/api/v1/games/${mv.id}/review`, {
    method: "PUT",
    body: { rating: 5, comment: "浏览器性能测试评价：响应稳定。" },
  });

  // 运行时启动票据与运行会话 Cookie（context.request 与浏览器共享 Cookie）。
  const launch = await api(`/launch/${mv.id}`, { method: "POST", maxRedirects: 0, acceptStatuses: [303] });
  const enterUrl = new URL(launch.headers()["location"], BASE).toString();
  await api(enterUrl, { maxRedirects: 0, acceptStatuses: [303] });

  // 通过真实浏览器上传存档、创建快照，并写入运行时存档/偏好/插件存储/诊断事件。
  const seeded = await page.evaluate(
    async ({ mv, mz, adminId, config }) => {
      const jsonPost = async (path, body) => {
        const res = await fetch(path, {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        });
        if (!res.ok) throw new Error(`${path} -> ${res.status()} ${await res.text()}`);
        return res.json();
      };
      const makeSave = (index, version) => {
        const head = `slot-${String(index).padStart(3, "0")} v${version} `;
        const body = '{"items":[1,2,3],"switches":[true,false],"note":"fixture save payload"}\n'.repeat(120);
        return `${head}${body}`;
      };
      const upload = async (start, end, version) => {
        const fd = new FormData();
        for (let i = start; i <= end; i++) {
          const name = `slot-${String(i).padStart(3, "0")}.rpgsave`;
          fd.append("files", new File([makeSave(i, version)], name, { type: "application/octet-stream" }));
        }
        const res = await fetch(`/api/v1/games/${mv.id}/saves`, { method: "POST", credentials: "same-origin", body: fd });
        if (!res.ok) throw new Error(`upload saves ${start}-${end} -> ${res.status()} ${await res.text()}`);
      };

      await upload(1, config.saves, 1);
      await upload(1, config.revisions, 2);

      const saveResponse = await fetch(`/api/v1/games/${mv.id}/saves`, { credentials: "same-origin" });
      const saves = (await saveResponse.json()).saves;
      const firstSave = saves.find((s) => s.name === "slot-001.rpgsave" && !s.deleted);
      if (!firstSave) throw new Error("uploaded slot save missing");

      for (let i = 1; i <= config.snapshots; i++) {
        await jsonPost(`/api/v1/games/${mv.id}/snapshots`, { name: `perf-snapshot-${i}`, note: `fixture snapshot ${i}` });
      }

      // MZ 游戏保留一个基础存档，确保双引擎运行路径都有数据。
      const mzFd = new FormData();
      mzFd.append("files", new File([makeSave(1, 1)], "slot-001.rmmzsave", { type: "application/octet-stream" }));
      const mzUpload = await fetch(`/api/v1/games/${mz.id}/saves`, { method: "POST", credentials: "same-origin", body: mzFd });
      if (!mzUpload.ok) throw new Error(`MZ save upload -> ${mzUpload.status()}`);

      const runtimeBase = `/play/${mv.key}/_rmo/api`;
      const runtimePut = async (name, text) => {
        const res = await fetch(`${runtimeBase}/files/${encodeURIComponent(name)}`, {
          method: "PUT",
          credentials: "same-origin",
          headers: { "X-RMO-Base-Version": "0", "X-RMO-Reason": "perf-seed", "Content-Type": "application/octet-stream" },
          body: text,
        });
        if (!res.ok) throw new Error(`runtime save PUT ${name} -> ${res.status()} ${await res.text()}`);
      };
      for (let i = 1; i <= config.runtimeSaves; i++) {
        await runtimePut(`runtime-${String(i).padStart(2, "0")}.rpgsave`, `runtime-save-${i}\n`.repeat(700));
      }

      await jsonPost(`${runtimeBase}/prefs`, {
        prefs: { touch: "auto", layout: "default", hideStatus: false, extraKeys: [{ code: 116, label: "F5" }] },
      });

      const changes = [];
      for (let i = 0; i < config.storageEntries; i++) {
        changes.push({
          key: `ls:perf-key-${String(i).padStart(3, "0")}`,
          value: `value-${i}-${"x".repeat(64 + (i % 16) * 16)}`,
          base_version: 0,
        });
      }
      const storageRes = await fetch(`${runtimeBase}/storage`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ changes }),
      });
      if (!storageRes.ok) throw new Error(`storage seed -> ${storageRes.status()} ${await storageRes.text()}`);

      for (let batch = 0; batch < config.events / 50; batch++) {
        const events = [];
        for (let i = 0; i < 50; i++) {
          const level = i % 10 === 0 ? "error" : i % 3 === 0 ? "warn" : "info";
          events.push({ level, message: `perf fixture event ${batch * 50 + i} ${"detail ".repeat(8)}` });
        }
        await jsonPost(`${runtimeBase}/events`, { events });
      }
      await jsonPost(`${runtimeBase}/heartbeat`, { hidden_seconds: 0 });

      return {
        mvId: mv.id,
        adminId,
        firstSaveId: firstSave.id,
      };
    },
    {
      mv,
      mz,
      adminId,
      config: {
        saves: SEED_SAVES,
        revisions: SEED_REVISIONS,
        snapshots: SEED_SNAPSHOTS,
        runtimeSaves: SEED_RUNTIME_SAVES,
        storageEntries: SEED_STORAGE_ENTRIES,
        events: SEED_EVENTS,
      },
    }
  );

  const overview = await (await api("/api/v1/admin/overview")).json();
  const dataset = {
    users: overview.users,
    games: overview.games,
    saves: overview.save_files,
    revisions: overview.revisions,
    snapshots: overview.snapshots,
    announcements: overview.announcements,
    pluginBytes: overview.plugin_bytes,
    errorEvents: overview.error_events,
    auditLogs: overview.audit_logs,
    usernames: usernames.length,
  };
  return { mv, adminId, ...seeded, dataset };
}

async function fetchResourceInfo(page, pathname) {
  return await page.evaluate(async (url) => {
    const res = await fetch(url, { credentials: "same-origin", cache: "no-store" });
    const bytes = (await res.arrayBuffer()).byteLength;
    return {
      status: res.status,
      etag: res.headers.get("etag") || "",
      encoding: res.headers.get("content-encoding") || "",
      cacheControl: res.headers.get("cache-control") || "",
      bytes,
    };
  }, pathname);
}

function defineCases(ctx) {
  const mvId = ctx.mv.id;
  const mvKey = ctx.mv.key;
  const adminId = ctx.adminId;
  const firstSaveId = ctx.firstSaveId;
  const runtime = `/play/${mvKey}`;

  const cases = [];
  const add = (component, id, title, pathname, options = {}) => {
    cases.push({
      component,
      id,
      title,
      path: pathname,
      method: options.method || "GET",
      headers: options.headers || {},
      body: options.body || null,
      expectStatus: options.expectStatus ?? 200,
      budgetMs: options.budgetMs ?? 300,
      expectEncoding: options.expectEncoding || "",
      tagInBody: !!options.tagInBody,
      tagInPath: !!options.tagInPath,
      kind: "fetch",
    });
  };

  // ----- 管理端 API（热路径，浏览器真实 fetch） -----
  add("管理端 API", "status", "状态 /api/v1/status", "/api/v1/status", { budgetMs: 100 });
  add("管理端 API", "me", "当前用户 /me", "/api/v1/me", { budgetMs: 100 });
  add("管理端 API", "announcements", "公告列表", "/api/v1/announcements", { budgetMs: 100 });
  add("管理端 API", "games", "游戏库列表 /games", "/api/v1/games", { budgetMs: 200 });
  add(
    "管理端 API",
    "game_detail",
    `游戏详情分页（${SEED_SAVES + SEED_RUNTIME_SAVES} 存档）`,
    `/api/v1/games/${mvId}?saves_page=1&saves_page_size=50&snapshots_page=1&snapshots_page_size=20`,
    { budgetMs: 350 }
  );
  add("管理端 API", "saves_list", "存档列表 /saves", `/api/v1/games/${mvId}/saves`, { budgetMs: 350 });
  add("管理端 API", "save_download", "存档下载", `/api/v1/games/${mvId}/saves/${firstSaveId}/download`, { budgetMs: 200 });
  add("管理端 API", "snapshots_list", "快照列表", `/api/v1/games/${mvId}/snapshots`, { budgetMs: 200 });
  add("管理端 API", "reviews", "评价列表", `/api/v1/games/${mvId}/reviews`, { budgetMs: 150 });
  add("管理端 API", "me_storage", "存储用量 /me/storage", "/api/v1/me/storage", { budgetMs: 200 });
  add("管理端 API", "playtime_stats", "个人游玩统计", "/api/v1/stats/playtime?days=30", { budgetMs: 250 });
  add("管理端 API", "admin_overview", "管理概览", "/api/v1/admin/overview", { budgetMs: 400 });
  add("管理端 API", "admin_games", "管理端游戏分页查询", "/api/v1/admin/games/query?sort=name&order=asc&page=1&page_size=50", {
    budgetMs: 300,
  });
  add("管理端 API", "admin_users", "管理端用户分页", "/api/v1/admin/users?page=1&page_size=50", { budgetMs: 300 });
  add("管理端 API", "admin_audit", "审计日志", "/api/v1/admin/audit?limit=100", { budgetMs: 200 });
  add("管理端 API", "admin_events", "统一事件流", "/api/v1/admin/events/stream?limit=80", { budgetMs: 250 });
  add("管理端 API", "admin_storage_backends", "存储后端列表", "/api/v1/admin/storage-backends", { budgetMs: 150 });
  add("管理端 API", "admin_stats", "全站游玩统计", "/api/v1/admin/stats/playtime?days=30", { budgetMs: 250 });
  add("管理端 API", "admin_usage", "存储用量报告", "/api/v1/admin/usage", { budgetMs: 300 });
  add(
    "管理端 API",
    "admin_user_saves",
    "管理员查看用户存档分页",
    `/api/v1/admin/users/${adminId}/games/${mvId}/saves?saves_page=1&saves_page_size=50&snapshots_page=1&snapshots_page_size=20`,
    { budgetMs: 350 }
  );
  add("管理端 API", "manager_index", "管理端 SPA 入口 HTML", "/", { budgetMs: 150 });
  add("管理端 API", "admin_game_query_mz", "管理端游戏搜索 Fixture", "/api/v1/admin/games/query?q=Fixture%20MZ&page=1&page_size=50", {
    budgetMs: 250,
  });

  // ----- 运行时（路径模式）静态与启动资源 -----
  add("运行时平台", "runtime_index", "注入后的游戏 index.html", `${runtime}/`, { budgetMs: 250, expectEncoding: "gzip" });
  add("运行时平台", "runtime_boot", "启动包 boot.js", `${runtime}/_rmo/boot.js`, { budgetMs: 500, expectEncoding: "gzip" });
  add("运行时平台", "runtime_js", "运行时脚本 runtime.js", `${runtime}/_rmo/runtime.js`, { budgetMs: 250, expectEncoding: "gzip" });
  add("运行时平台", "worker_js", "并行 Worker 运行时 worker.js", `${runtime}/_rmo/worker.js`, { budgetMs: 200, expectEncoding: "gzip" });
  add("运行时平台", "sw_js", "游戏 Service Worker sw.js", `${runtime}/_rmo/sw.js`, { budgetMs: 150, expectEncoding: "gzip" });
  add("运行时平台", "game_asset_json", "游戏 JSON 资源（512 KiB）", `${runtime}/data/Map001.json`, {
    budgetMs: 300,
    expectEncoding: "gzip",
  });
  add("运行时平台", "game_asset_bin", "游戏二进制资源（1 MiB）", `${runtime}/img/scene.png`, { budgetMs: 300 });
  add("运行时平台", "game_css_rewrite", "路径模式 CSS 重写", `${runtime}/css/game.css`, { budgetMs: 150 });

  // ----- 运行时 API -----
  add("运行时 API", "runtime_files", "运行时会话存档文件列表 /files", `${runtime}/_rmo/api/files`, { budgetMs: 250 });
  add("运行时 API", "runtime_save_get", "运行时读取存档", `${runtime}/_rmo/api/files/slot-001.rpgsave`, { budgetMs: 150 });
  add("运行时 API", "runtime_assets", "资源目录列表 /assets?dir=data", `${runtime}/_rmo/api/assets?dir=data`, { budgetMs: 150 });
  add("运行时 API", "runtime_asset_stat", "资源元数据探测 /assets?path=", `${runtime}/_rmo/api/assets?path=data%2FMap001.json`, {
    budgetMs: 100,
  });
  add("运行时 API", "runtime_storage_get", "插件存储读取（80 项）", `${runtime}/_rmo/api/storage`, { budgetMs: 150 });
  add("运行时 API", "runtime_prefs_get", "运行偏好读取", `${runtime}/_rmo/api/prefs`, { budgetMs: 100 });
  add("运行时 API", "runtime_prefs_global_get", "全局运行偏好读取", `${runtime}/_rmo/api/prefs/global`, { budgetMs: 100 });
  add("运行时 API", "runtime_heartbeat", "游玩心跳写入", `${runtime}/_rmo/api/heartbeat`, {
    method: "POST",
    body: JSON.stringify({ hidden_seconds: 0 }),
    headers: { "Content-Type": "application/json" },
    budgetMs: 200,
  });
  add("运行时 API", "runtime_storage_post", "插件存储写入", `${runtime}/_rmo/api/storage`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      changes: [{ key: "ls:perf-write-__TAG__", value: "browser-perf-write-value-__TAG__", base_version: 0 }],
    }),
    // 每个样本使用唯一键，避免重复写入触发版本冲突。
    tagInBody: true,
    budgetMs: 250,
  });
  add("运行时 API", "runtime_prefs_post", "运行偏好写入", `${runtime}/_rmo/api/prefs`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ prefs: { touch: "auto", layout: "default", hideStatus: false, perfTag: "__TAG__" } }),
    tagInBody: true,
    budgetMs: 200,
  });
  add("运行时 API", "runtime_events_post", "诊断事件批量上报", `${runtime}/_rmo/api/events`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      events: Array.from({ length: 12 }, (_, i) => ({
        level: "info",
        message: `perf browser event ${i} __TAG__ ${"detail ".repeat(6)}`,
      })),
    }),
    tagInBody: true,
    budgetMs: 250,
  });
  add("运行时 API", "runtime_save_put", "运行时写入新存档", `${runtime}/_rmo/api/files/perf-write-__TAG__.rpgsave`, {
    method: "PUT",
    headers: { "X-RMO-Base-Version": "0", "X-RMO-Reason": "game", "Content-Type": "application/octet-stream" },
    body: "runtime-browser-perf-save-payload\n".repeat(400),
    tagInPath: true,
    budgetMs: 300,
  });

  // ----- 冷启动：重启服务进程后首次请求（缓存全部为冷） -----
  const cold = (id, title, pathname, budgetMs, options = {}) => {
    const c = {
      component: "冷启动",
      id: `cold_${id}`,
      title,
      path: pathname,
      method: "GET",
      headers: {},
      body: null,
      expectStatus: 200,
      budgetMs,
      expectEncoding: options.expectEncoding || "",
      kind: "fetch",
    };
    cases.push(c);
  };
  cold("boot", "冷启动首次生成 boot.js", `${runtime}/_rmo/boot.js`, 1200, { expectEncoding: "gzip" });
  cold("index", "冷启动首次注入 index.html", `${runtime}/`, 500, { expectEncoding: "gzip" });
  cold("detail", "冷启动首次游戏详情", `/api/v1/games/${mvId}?saves_page=1&saves_page_size=50`, 700);
  cold("overview", "冷启动首次管理概览", "/api/v1/admin/overview", 700);
  cold("json", "冷启动首次压缩 JSON 资源", `${runtime}/data/Map001.json`, 450, { expectEncoding: "gzip" });
  cold("runtime_js", "冷启动首次 runtime.js", `${runtime}/_rmo/runtime.js`, 300, { expectEncoding: "gzip" });

  return cases;
}

function buildConditionalCases(etags, ctx) {
  const runtime = `/play/${ctx.mv.key}`;
  const add304 = (id, title, pathname, etag, budgetMs = 150) => ({
    component: "ETag 304",
    id: `etag_${id}`,
    title,
    path: pathname,
    method: "GET",
    headers: { "If-None-Match": etag },
    body: null,
    expectStatus: 304,
    budgetMs,
    expectEncoding: "",
    kind: "fetch",
  });
  const cases = [];
  if (etags.boot?.etag) cases.push(add304("boot", "boot.js 条件请求 304", `${runtime}/_rmo/boot.js`, etags.boot.etag, 150));
  if (etags.index?.etag) cases.push(add304("index", "index.html 条件请求 304", `${runtime}/`, etags.index.etag, 150));
  if (etags.json?.etag) cases.push(add304("game_asset", "JSON 资源条件请求 304", `${runtime}/data/Map001.json`, etags.json.etag, 150));
  if (etags.runtimeJS?.etag)
    cases.push(add304("runtime_js", "runtime.js 条件请求 304", `${runtime}/_rmo/runtime.js`, etags.runtimeJS.etag, 150));
  return cases;
}

async function measureFetches(page, caseDef, warmup, samples) {
  const serializable = {
    path: caseDef.path,
    method: caseDef.method,
    headers: caseDef.headers,
    body: caseDef.body,
    tagInBody: !!caseDef.tagInBody,
    tagInPath: !!caseDef.tagInPath,
    expectStatus: caseDef.expectStatus,
  };
  return await page.evaluate(
    async ({ def, warmup, samples }) => {
      const runOne = async (tag) => {
        const url = def.tagInPath ? def.path.replaceAll("__TAG__", tag) : def.path;
        const body =
          def.body === null || def.body === undefined ? undefined : def.tagInBody ? def.body.replaceAll("__TAG__", tag) : def.body;
        const absolute = new URL(url, location.href).href;
        performance.clearResourceTimings();
        const t0 = performance.now();
        try {
          const res = await fetch(url, {
            method: def.method,
            credentials: "same-origin",
            cache: "no-store",
            headers: def.headers,
            body,
          });
          const status = res.status;
          const contentEncoding = res.headers.get("content-encoding") || "";
          const etag = res.headers.get("etag") || "";
          await res.arrayBuffer();
          const wallEnd = performance.now();
          // 让 Resource Timing 条目入队后读取完整浏览器计时。
          await new Promise((resolve) => setTimeout(resolve, 0));
          const entries = performance.getEntriesByType("resource");
          const entry = entries.filter((e) => e.name === absolute && e.startTime >= t0 - 5).sort((a, b) => b.startTime - a.startTime)[0];
          if (!entry) {
            return {
              error: `missing PerformanceResourceTiming entry for ${absolute}`,
              status,
              total: wallEnd - t0,
              ttfb: wallEnd - t0,
              download: 0,
              timingSource: "wall",
            };
          }
          const requestStart = entry.requestStart > 0 ? entry.requestStart : entry.startTime;
          return {
            status,
            ttfb: Math.max(0, entry.responseStart - requestStart),
            download: Math.max(0, entry.responseEnd - entry.responseStart),
            total: Math.max(0, entry.responseEnd - entry.startTime),
            wall: wallEnd - t0,
            transferSize: Number(entry.transferSize) || 0,
            encodedBodySize: Number(entry.encodedBodySize) || 0,
            decodedBodySize: Number(entry.decodedBodySize) || 0,
            contentEncoding,
            etag,
            timingSource: "entry",
          };
        } catch (error) {
          return {
            error: error && error.message ? String(error.message) : String(error),
            status: 0,
            total: performance.now() - t0,
            ttfb: performance.now() - t0,
            download: 0,
            timingSource: "wall",
          };
        }
      };

      let seq = 0;
      for (let i = 0; i < warmup; i++) {
        await runOne(`w${seq++}`);
      }
      const runs = [];
      for (let i = 0; i < samples; i++) {
        runs.push(await runOne(`s${seq++}`));
      }
      return runs;
    },
    { def: serializable, warmup, samples }
  );
}

async function runFetchCases(page, cases, samples, warmup, budgetScale, componentPrefix = "") {
  const results = [];
  for (const caseDef of cases) {
    const runs = await measureFetches(page, caseDef, warmup, samples);
    const stats = summarize(runs);
    const failures = [];
    const badStatus = runs.filter((r) => r?.status !== caseDef.expectStatus);
    const errored = runs.filter((r) => r?.error);
    if (errored.length > 0) failures.push(errored[0].error);
    if (badStatus.length > 0) {
      failures.push(`状态码 ${badStatus[0]?.status ?? "?"}，预期 ${caseDef.expectStatus}`);
    }
    if (caseDef.expectEncoding) {
      const missingEncoding = runs.some((r) => r?.contentEncoding !== caseDef.expectEncoding);
      if (missingEncoding) failures.push(`Content-Encoding 非 ${caseDef.expectEncoding}`);
    }
    const budgetMs = Number((caseDef.budgetMs * budgetScale).toFixed(2));
    if (stats.total.median !== null && stats.total.median > budgetMs) {
      failures.push(`中位总耗时 ${formatMs(stats.total.median)} 超过预算 ${formatMs(budgetMs)}`);
    }
    results.push({
      ...caseDef,
      ...stats,
      component: componentPrefix ? `${componentPrefix}${caseDef.component}` : caseDef.component,
      budgetMs,
      passed: failures.length === 0,
      error: failures.length === 0 ? null : failures.join("；"),
    });
  }
  return results;
}

async function measureNavigation(page, base, navCase) {
  await page.goto("about:blank");
  const cdp = await page.context().newCDPSession(page);
  try {
    await cdp.send("Network.enable");
    await cdp.send("Network.clearBrowserCache");
    await cdp.send("Network.setCacheDisabled", { cacheDisabled: true });
  } catch {
    /* CDP 不可用时仍依靠无缓存 fetch 测试 */
  }
  try {
    await page.goto(base + navCase.path, { waitUntil: "domcontentloaded", timeout: 20000 });
    if (navCase.selector) await page.waitForSelector(navCase.selector, { timeout: 15000 });
    await page.waitForLoadState("networkidle", { timeout: 15000 }).catch(() => {});
    const data = await page.evaluate(() => {
      const nav = performance.getEntriesByType("navigation")[0];
      const resources = performance.getEntriesByType("resource").map((e) => ({
        name: e.name,
        initiatorType: e.initiatorType,
        startTime: e.startTime,
        requestStart: e.requestStart,
        responseStart: e.responseStart,
        responseEnd: e.responseEnd,
        transferSize: e.transferSize,
        decodedBodySize: e.decodedBodySize,
      }));
      const api = resources.filter((r) => {
        try {
          return new URL(r.name).pathname.startsWith("/api/v1/");
        } catch {
          return false;
        }
      });
      const lastEnd = Math.max(nav.loadEventEnd || 0, ...resources.map((r) => r.responseEnd || 0));
      return {
        ttfb: nav ? Math.max(0, nav.responseStart - (nav.requestStart || nav.startTime)) : 0,
        load: nav ? Math.max(0, nav.loadEventEnd - nav.startTime) : 0,
        total: Math.max(0, lastEnd - (nav ? nav.startTime : 0)),
        resources: resources.length,
        apiCount: api.length,
        apiMax: api.reduce((m, r) => Math.max(m, Math.max(0, r.responseEnd - r.startTime)), 0),
        apiTotal: api.reduce((m, r) => m + Math.max(0, r.responseEnd - r.startTime), 0),
        transferBytes: resources.reduce((m, r) => m + (Number(r.transferSize) || 0), 0),
      };
    });
    return data;
  } finally {
    await cdp.detach().catch(() => {});
  }
}

async function measureSpaClick(page, base, clickCase, samples) {
  const runs = [];
  const cdp = await page.context().newCDPSession(page);
  try {
    await cdp.send("Network.enable").catch(() => {});
    for (let i = 0; i < samples; i++) {
      if (i === 0) await cdp.send("Network.clearBrowserCache").catch(() => {});
      await page.goto(base + "/library", { waitUntil: "domcontentloaded", timeout: 20000 });
      await page.waitForSelector(".game-card, .empty-box", { timeout: 15000 });
      await page.waitForLoadState("networkidle", { timeout: 15000 }).catch(() => {});
      await page.evaluate(() => {
        const state = { t0: performance.now(), actualClick: null, longTasks: [], observer: null };
        window.__rmoPerfClick = state;
        try {
          state.observer = new PerformanceObserver((list) => {
            for (const entry of list.getEntries()) {
              if (state.actualClick !== null && entry.startTime >= state.actualClick - 5) state.longTasks.push(entry.duration);
            }
          });
          state.observer.observe({ entryTypes: ["longtask"] });
        } catch {
          /* longtask 观察不可用时忽略 */
        }
        document.addEventListener(
          "click",
          () => {
            if (state.actualClick === null) state.actualClick = performance.now();
          },
          { capture: true, once: true }
        );
      });
      const link = page.getByRole("link", { name: clickCase.linkName, exact: true }).first();
      if ((await link.count()) === 0) throw new Error(`找不到导航链接：${clickCase.linkName}`);
      await link.click();
      await page.waitForFunction((target) => location.pathname === target, clickCase.path, { timeout: 15000 });
      await page.waitForSelector(clickCase.selector, { timeout: 15000 });
      // 等待两帧绘制，把点击后的首屏渲染纳入“数据可见”耗时。
      await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      const data = await page.evaluate(() => {
        const state = window.__rmoPerfClick;
        const baseTime = state.actualClick ?? state.t0;
        const entries = performance.getEntriesByType("resource").filter((e) => e.startTime >= baseTime - 5);
        const api = entries.filter((e) => {
          try {
            return new URL(e.name).pathname.startsWith("/api/v1/");
          } catch {
            return false;
          }
        });
        const firstApi = api.reduce((m, e) => Math.min(m, Math.max(0, e.responseStart - baseTime)), Number.POSITIVE_INFINITY);
        return {
          clickToReady: performance.now() - baseTime,
          clickToFirstApi: Number.isFinite(firstApi) ? firstApi : performance.now() - baseTime,
          apiCount: api.length,
          apiMax: api.reduce((m, e) => Math.max(m, Math.max(0, e.responseEnd - e.startTime)), 0),
          apiTotal: api.reduce((m, e) => m + Math.max(0, e.responseEnd - e.startTime), 0),
          longTaskMax: state.longTasks.length ? Math.max(...state.longTasks) : 0,
          longTaskTotal: state.longTasks.reduce((sum, v) => sum + v, 0),
          resourceCount: entries.length,
          transferBytes: entries.reduce((sum, e) => sum + (Number(e.transferSize) || 0), 0),
          apiPaths: [...new Set(api.map((e) => new URL(e.name).pathname))],
        };
      });
      runs.push(data);
    }
  } finally {
    await cdp.detach().catch(() => {});
  }
  const stat = (key) => {
    const sorted = runs
      .map((r) => r[key])
      .filter((v) => Number.isFinite(v))
      .sort((a, b) => a - b);
    return { min: sorted[0] ?? 0, median: quantile(sorted, 0.5), p95: quantile(sorted, 0.95), max: sorted[sorted.length - 1] ?? 0 };
  };
  const first = runs[0];
  const total = stat("clickToReady");
  const ttfb = stat("clickToFirstApi");
  const budgetMs = Number((600 * BUDGET_SCALE).toFixed(2));
  const failures = [];
  if (total.median > budgetMs) failures.push(`点击到数据可见 ${formatMs(total.median)} 超过预算 ${formatMs(budgetMs)}`);
  return {
    component: "真实SPA点击",
    kind: "spa_click",
    id: `click_${clickCase.id}`,
    title: clickCase.title,
    path: clickCase.path,
    method: "GET",
    status: 200,
    ttfb,
    total,
    download: { min: 0, median: 0, p95: 0, max: 0 },
    decodedBytes: first.transferBytes,
    encodedBytes: first.transferBytes,
    transferBytes: first.transferBytes,
    encoding: "",
    budgetMs,
    passed: failures.length === 0,
    error: failures.length === 0 ? null : failures.join("；"),
    firstTotalMs: first.clickToReady,
    apiCount: first.apiCount,
    apiMaxMs: Math.max(...runs.map((r) => r.apiMax)),
    apiTotalMs: Math.max(...runs.map((r) => r.apiTotal)),
    longTaskMs: Math.max(...runs.map((r) => r.longTaskMax)),
    resourceCount: first.resourceCount,
    apiPaths: first.apiPaths,
    timingSource: "entry",
    samples,
  };
}

async function main() {
  let browser = null;
  let results = [];
  const pageErrors = [];
  try {
    if (!fs.existsSync(bin)) {
      throw new Error(`server binary not found: ${bin}（先运行 go build -o rmo . 或设置 RMO_BIN）`);
    }
    child = startServer();
    await waitForServer(BASE, child, { timeoutMs: 20000 });

    browser = await launchBrowser({
      args: [
        ...(process.platform === "linux" ? ["--no-sandbox", "--disable-dev-shm-usage"] : []),
        "--autoplay-policy=no-user-gesture-required",
      ],
    });
    const context = await browser.newContext({
      viewport: { width: 1360, height: 900 },
      locale: "zh-CN",
      serviceWorkers: "block",
    });
    const page = await context.newPage();
    page.on("pageerror", (e) => pageErrors.push(e.message));
    await page.goto(BASE + "/api/v1/status", { waitUntil: "domcontentloaded" });

    if (!jsonOutput) console.log("真实浏览器后端平台组件响应耗时测试");
    if (!jsonOutput) console.log(`服务二进制: ${bin}`);
    if (!jsonOutput) console.log(`浏览器: ${browser.version()} (${process.env.RMO_BROWSER || "auto"})`);
    if (!jsonOutput) console.log(`采样: ${SAMPLES} 轮，预算倍率: ${BUDGET_SCALE}`);

    const ctx = await seed(context, page);
    if (!jsonOutput) {
      console.log(`数据规模: ${JSON.stringify(ctx.dataset)}`);
      console.log("");
    }

    // 重启服务，确保冷启动用例面对完全空的内存缓存。
    await restartServer();
    // 建立浏览器到新进程的连接，不请求任何被测缓存。
    await page.evaluate(() => fetch("/api/v1/status", { credentials: "same-origin", cache: "no-store" }).then((r) => r.arrayBuffer()));

    const allCases = defineCases(ctx);
    const coldCases = allCases.filter((c) => c.component === "冷启动");
    const warmCases = allCases.filter((c) => c.component !== "冷启动");

    const coldResults = await runFetchCases(page, coldCases, 1, 0, BUDGET_SCALE);
    results = results.concat(coldResults);

    const warmResults = await runFetchCases(page, warmCases, SAMPLES, 2, BUDGET_SCALE);
    results = results.concat(warmResults);

    const runtime = `/play/${ctx.mv.key}`;
    const etags = {
      boot: await fetchResourceInfo(page, `${runtime}/_rmo/boot.js`),
      index: await fetchResourceInfo(page, `${runtime}/`),
      json: await fetchResourceInfo(page, `${runtime}/data/Map001.json`),
      runtimeJS: await fetchResourceInfo(page, `${runtime}/_rmo/runtime.js`),
    };
    const conditionalCases = buildConditionalCases(etags, ctx);
    const conditionalResults = await runFetchCases(page, conditionalCases, SAMPLES, 2, BUDGET_SCALE);
    results = results.concat(conditionalResults);

    // 真实页面导航：管理端核心页面的导航 TTFB + 页面完成耗时与 API 子请求统计。
    const navPage = await context.newPage();
    const navCases = [
      { id: "nav_library", title: "游戏库 /library", path: "/library", selector: ".game-card" },
      { id: "nav_detail", title: "游戏详情 /games/:id", path: `/games/${ctx.mv.id}`, selector: ".saves-panel .el-table__row" },
      { id: "nav_admin_overview", title: "管理概览 /admin/overview", path: "/admin/overview", selector: ".overview-page .stat-card" },
      { id: "nav_admin_games", title: "游戏管理 /admin/games", path: "/admin/games", selector: ".games-panel .el-table__row" },
      { id: "nav_admin_storage", title: "存储后端 /admin/storage", path: "/admin/storage", selector: ".usage-panel .usage-totals" },
      { id: "nav_admin_users", title: "用户管理 /admin/users", path: "/admin/users", selector: ".users-panel .el-table__row" },
    ];
    for (const navCase of navCases) {
      const data = await measureNavigation(navPage, BASE, navCase);
      const budgetMs = Number((4000 * BUDGET_SCALE).toFixed(2));
      const failures = [];
      if (data.ttfb > 1500 * BUDGET_SCALE) failures.push(`导航 TTFB ${formatMs(data.ttfb)} 超过预算`);
      if (data.total > budgetMs) failures.push(`页面完成 ${formatMs(data.total)} 超过预算 ${formatMs(budgetMs)}`);
      results.push({
        component: "真实页面导航",
        id: navCase.id,
        title: navCase.title,
        path: navCase.path,
        method: "GET",
        status: 200,
        ttfb: { min: data.ttfb, median: data.ttfb, p95: data.ttfb, max: data.ttfb },
        total: { min: data.total, median: data.total, p95: data.total, max: data.total },
        download: { min: 0, median: 0, p95: 0, max: 0 },
        decodedBytes: data.transferBytes,
        encodedBytes: data.transferBytes,
        transferBytes: data.transferBytes,
        encoding: "",
        budgetMs,
        passed: failures.length === 0,
        error: failures.length === 0 ? null : failures.join("；"),
        navLoadMs: data.load,
        apiCount: data.apiCount,
        apiMaxMs: data.apiMax,
        apiTotalMs: data.apiTotal,
        resourceCount: data.resources,
        timingSource: "entry",
        samples: 1,
      });
    }
    await navPage.close().catch(() => {});

    // 真实 SPA 点击：从游戏库点击侧边导航到游戏管理/存储后端，测点击到数据可见的实际耗时。
    const clickPage = await context.newPage();
    const clickCases = [
      {
        id: "games",
        title: "点击 游戏管理",
        linkName: "游戏管理",
        path: "/admin/games",
        selector: ".games-panel .el-table__row, .games-panel .state-box",
      },
      {
        id: "storage",
        title: "点击 存储后端（存储管理）",
        linkName: "存储后端",
        path: "/admin/storage",
        selector: ".usage-panel .usage-totals, .usage-panel .usage-error",
      },
    ];
    const clickSamples = Math.min(SAMPLES, 5);
    for (const clickCase of clickCases) {
      const result = await measureSpaClick(clickPage, BASE, clickCase, clickSamples);
      result.samples = clickSamples;
      results.push(result);
    }
    await clickPage.close().catch(() => {});

    const failed = results.filter((r) => !r.passed);
    const summary = {
      binary: bin,
      browser: browser.version(),
      samples: SAMPLES,
      budgetScale: BUDGET_SCALE,
      dataset: ctx.dataset,
      pageErrors,
      results,
      passed: results.length - failed.length,
      failed: failed.map((r) => r.id),
    };

    if (jsonOutput) {
      console.log(JSON.stringify(summary, null, 2));
    } else {
      const columns = [
        ["组件", 16],
        ["用例", 34],
        ["首字节", 12],
        ["总耗时", 12],
        ["p95", 12],
        ["体积", 11],
        ["预算", 12],
        ["结果", 6],
      ];
      console.log(columns.map(([name, width], i) => pad(name, width, i >= 2 && i <= 6 ? "right" : "left")).join(" "));
      console.log("-".repeat(columns.reduce((n, [, w]) => n + w + 1, 0)));
      for (const r of results) {
        const sizeLabel = r.encoding === "gzip" ? `${formatBytes(r.decodedBytes)} gz` : formatBytes(r.decodedBytes);
        const row = [
          pad(truncateDisplay(r.component, 16), 16),
          pad(truncateDisplay(r.title, 34), 34),
          pad(formatMs(r.ttfb.median), 12, "right"),
          pad(formatMs(r.total.median), 12, "right"),
          pad(formatMs(r.total.p95), 12, "right"),
          pad(sizeLabel, 11, "right"),
          pad(formatMs(r.budgetMs), 12, "right"),
          `  ${r.passed ? "PASS" : "FAIL"}`,
        ];
        console.log(row.join(" "));
        if (r.error) console.log(`    ${r.error}`);
        if (r.kind === "spa_click") {
          console.log(
            `    首次点击 ${formatMs(r.firstTotalMs)}；首字节列为点击到首个 API 返回，总耗时列为点击到数据可见（含两帧渲染）；API ${r.apiCount} 条，最长 ${formatMs(r.apiMaxMs)}，长任务 ${formatMs(r.longTaskMs)}`
          );
        } else if (r.apiCount !== undefined) {
          console.log(
            `    API ${r.apiCount} 条，最长 ${formatMs(r.apiMaxMs)}，合计 ${formatMs(r.apiTotalMs)}；导航 load ${formatMs(r.navLoadMs)}`
          );
        }
      }
      console.log("");
      console.log(
        "首字节 = PerformanceResourceTiming.responseStart - requestStart；总耗时 = responseEnd - startTime；p95 取总耗时；体积为 decodedBodySize（gzip 响应对应压缩前大小）。"
      );
      console.log(
        "冷启动在重启服务进程后每个用例只请求一次；热路径先预热 2 次再采样；所有请求均使用 cache: 'no-store' 且禁用 Service Worker。"
      );
      console.log(
        "真实SPA点击从捕获到的 click 事件计时到目标数据可见并完成两帧绘制，包含路由懒加载 chunk、组件渲染和页面内 API 请求；首次点击前清空浏览器缓存。"
      );
      const passedCount = results.length - failed.length;
      console.log(`结果：${passedCount}/${results.length} 通过` + (failed.length ? `，失败：${failed.map((r) => r.id).join(", ")}` : ""));
      if (pageErrors.length) console.log(`页面错误：${pageErrors.join(" | ")}`);
    }

    if (failed.length > 0 || pageErrors.length > 0) process.exitCode = 1;
  } finally {
    if (browser) await browser.close().catch(() => {});
    await stopServer();
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}

try {
  await main();
} catch (error) {
  console.error("PERF BROWSER TEST FAILED:", error);
  if (logs) console.error(logs.slice(-4000));
  process.exitCode = 1;
}
