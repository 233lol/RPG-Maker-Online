// Self-contained browser E2E regression using synthetic MV/MZ fixture games,
// a freshly built server binary and a Chromium-based browser.
//   RMO_BIN=./rmo node tests/e2e/browser-fixtures.mjs
// Covers: first-run setup UI, scan/register UI, manager detail page, account
// menu/password policy, library URL filters, command palette, game access UI,
// path-mode game runtime, root-absolute CSS/fetch rewrite, runtime settings/
// global defaults/preset export and plugin storage sync.
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { createFixtureGames } from "../fixtures/games.mjs";
import { launchBrowser } from "./common.mjs";
import { waitForServer } from "./process.mjs";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const bin = process.env.RMO_BIN || path.join(repoRoot, process.platform === "win32" ? "rmo.exe" : "rmo");
const port = Number(process.env.RMO_TEST_PORT || 18091);
const BASE = `http://127.0.0.1:${port}`;
const ADMIN_USER = "admin";
const ADMIN_PASS = "admin12345";

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-browser-fixture-"));
const fixtures = createFixtureGames(path.join(tmp, "games"));
const dataDir = path.join(tmp, "data");

// Worker scripts used by the parallel worker_threads + virtual fs regression.
fs.writeFileSync(
  path.join(fixtures.mvRoot, "www/js/fs_worker.js"),
  [
    'const fs = require("fs");',
    'const { parentPort, workerData } = require("worker_threads");',
    'const system = JSON.parse(fs.readFileSync("/rpg/www/data/System.json", "utf8"));',
    'const extra = fs.existsSync("/rpg/www/js/rpg_core.js") ? "core" : "missing";',
    'fs.writeFileSync("/rpg/www/save/worker-result.rpgsave", "parallel-worker-save:" + system.gameTitle + ":" + workerData.tag);',
    "parentPort.postMessage({ title: system.gameTitle, tag: workerData.tag, sum: workerData.a + workerData.b, extra });",
  ].join("\n")
);
fs.writeFileSync(
  path.join(fixtures.mvRoot, "www/js/fallback_worker.js"),
  [
    'const cp = require("child_process");',
    'const { parentPort } = require("worker_threads");',
    "parentPort.postMessage({ fallback: true, moduleType: typeof cp });",
  ].join("\n")
);
fs.writeFileSync(path.join(fixtures.mvRoot, "www/js/esm_worker_dep.mjs"), "export const factor = 4;\n");
fs.writeFileSync(
  path.join(fixtures.mvRoot, "www/js/esm_worker.mjs"),
  [
    'import { parentPort, workerData } from "worker_threads";',
    'import { factor as f } from "./esm_worker_dep.mjs";',
    "export const doubled = workerData.n * f;",
    "parentPort.postMessage({ esm: true, value: doubled, filename: import.meta.filename, dirname: import.meta.dirname, url: import.meta.url });",
  ].join("\n")
);

let logs = "";
function startServer() {
  const child = spawn(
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
    ],
    { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] }
  );
  child.stdout.on("data", (d) => (logs += d));
  child.stderr.on("data", (d) => (logs += d));
  return child;
}

const child = startServer();
let browser = null;

async function main() {
  await waitForServer(BASE, child, { timeoutMs: 20000 });

  browser = await launchBrowser({
    args: [
      ...(process.platform === "linux" ? ["--no-sandbox", "--disable-dev-shm-usage"] : []),
      "--autoplay-policy=no-user-gesture-required",
    ],
  });
  const context = await browser.newContext({ viewport: { width: 1360, height: 900 }, locale: "zh-CN" });
  const page = await context.newPage();
  page.on("dialog", (d) => d.accept().catch(() => {}));
  const pageErrors = [];
  page.on("pageerror", (e) => pageErrors.push(e.message));

  // ---------- 1. First-run setup via UI ----------
  console.log("[1] first-run setup UI");
  await page.goto(BASE + "/", { waitUntil: "domcontentloaded" });
  await page.waitForURL("**/setup", { timeout: 15000 });
  await page.getByPlaceholder(/3-32 位字母/).fill(ADMIN_USER);
  await page.getByPlaceholder(/请输入密码|至少 8 位/).fill(ADMIN_PASS);
  await page.getByPlaceholder("再次输入密码").fill(ADMIN_PASS);
  await page.getByRole("button", { name: "创建并进入游戏库" }).click();
  await page.waitForURL("**/library", { timeout: 15000 });
  await page.waitForSelector(".empty-box, .game-card", { timeout: 10000 });
  console.log("  setup + empty library OK");

  // ---------- 2. Scan + register fixture games via UI ----------
  console.log("[2] scan + register UI");
  await page.getByRole("link", { name: "游戏管理", exact: true }).click();
  await page.waitForSelector(".scan-panel");
  await page.locator(".scan-row input").fill(fixtures.root);
  await page.getByRole("button", { name: "扫描目录" }).click();
  await page.waitForFunction(() => document.querySelectorAll(".cand-name").length >= 2, null, { timeout: 15000 });
  assert.equal(await page.locator(".cand-name").count(), 2, "both fixture games detected");
  await page.getByRole("button", { name: /登记所选/ }).click();
  await page.waitForSelector(".result-note", { timeout: 15000 });
  const note = await page.locator(".result-note").innerText();
  assert.match(note, /成功登记\s*2\s*个/, `registration result: ${note}`);

  const req = context.request;
  assert.equal(
    (await req.post(BASE + "/api/v1/login", { data: { username: ADMIN_USER, password: ADMIN_PASS } })).status(),
    200,
    "api login"
  );
  const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "fixture MV and MZ games listed");
  console.log("  registered:", mv.name, mz.name);

  // ---------- 3. Manager library + detail page summary/snapshot ----------
  console.log("[3] library + game detail UI");
  await page.getByRole("link", { name: "游戏库", exact: true }).click();
  await page.waitForSelector(".game-card", { timeout: 10000 });
  assert.equal(await page.locator(".game-card").count(), 2, "library shows both fixtures");

  // Upload 55 intentionally unparseable slot saves so the detail table
  // paginates (default 50 rows per page), then create a snapshot.
  const uploadStatus = await page.evaluate(async (gameId) => {
    const fd = new FormData();
    for (let i = 1; i <= 55; i++) {
      fd.append("files", new File(["not-a-real-save"], `file${i}.rpgsave`, { type: "application/octet-stream" }));
    }
    const res = await fetch(`/api/v1/games/${gameId}/saves`, { method: "POST", credentials: "same-origin", body: fd });
    return res.status;
  }, mv.id);
  assert.equal(uploadStatus, 200, "upload fixture saves");
  const snapStatus = await page.evaluate(async (gameId) => {
    const res = await fetch(`/api/v1/games/${gameId}/snapshots`, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name: "ci-snapshot", note: "fixture snapshot" }),
    });
    return res.status;
  }, mv.id);
  assert.equal(snapStatus, 201, "create fixture snapshot");

  await page.goto(`${BASE}/games/${mv.id}`, { waitUntil: "networkidle" });
  await page.waitForSelector(".saves-panel .el-table__row");
  const rows = page.locator(".saves-panel .el-table__body-wrapper .el-table__row");
  assert.equal(await rows.count(), 50, "default page size renders 50 rows");
  const pager = page.locator(".saves-panel .el-pagination");
  await pager.waitFor({ state: "visible", timeout: 5000 });
  const pagerText = await pager.innerText();
  assert.match(pagerText, /\b55\b/, `pagination total: ${pagerText}`);
  const savesText = await page.locator(".saves-panel").innerText();
  assert.match(savesText, /未识别存档格式/, "unparseable slot save flagged in UI");
  assert.ok(savesText.includes("file1.rpgsave"), "save filename listed");
  const snapText = await page.locator(".snapshots-panel").innerText();
  assert.ok(snapText.includes("ci-snapshot"), "snapshot listed in detail UI");

  // Selection is preserved across pages (reserve-selection) and reflected in
  // the batch action counter.
  await rows.first().locator(".el-checkbox").click();
  await page.locator(".saves-panel .el-pager li.number").filter({ hasText: /^2$/ }).click();
  await page.waitForFunction(() => document.querySelectorAll(".saves-panel .el-table__body-wrapper .el-table__row").length === 5, null, {
    timeout: 5000,
  });
  assert.equal(await rows.count(), 5, "second page renders the remaining 5 rows");
  await rows.first().locator(".el-checkbox").click();
  await page.waitForFunction(() => (document.querySelector(".saves-panel")?.textContent || "").includes("(2)"), null, {
    timeout: 5000,
  });
  await page.locator(".saves-panel .el-pagination .btn-prev").click();
  await page.waitForFunction(() => document.querySelectorAll(".saves-panel .el-table__body-wrapper .el-table__row").length === 50, null, {
    timeout: 5000,
  });
  const firstChecked = await rows
    .first()
    .locator(".el-checkbox")
    .evaluate((el) => el.classList.contains("is-checked"));
  assert.equal(firstChecked, true, "previous page selection remains checked");

  // Admin users table: action column must not cover the status column at the
  // default desktop width (regression for oversized fixed action width).
  await page.goto(`${BASE}/admin/users`, { waitUntil: "networkidle" });
  await page.waitForSelector(".users-panel .el-table__row");
  const usersLayout = await page.evaluate(() => {
    const table = document.querySelector(".users-panel .el-table");
    if (!table) return null;
    const action = table.querySelector(".el-table__header-wrapper th.user-actions-col");
    const status = action && action.previousElementSibling;
    const wrap = table.querySelector(".el-scrollbar__wrap");
    const actionRect = action && action.getBoundingClientRect();
    const statusRect = status && status.getBoundingClientRect();
    return {
      scrollWidth: wrap ? wrap.scrollWidth : table.scrollWidth,
      clientWidth: wrap ? wrap.clientWidth : table.clientWidth,
      statusRight: statusRect ? statusRect.right : null,
      actionsLeft: actionRect ? actionRect.left : null,
    };
  });
  assert.ok(usersLayout, "users table rendered");
  assert.ok(
    usersLayout.scrollWidth <= usersLayout.clientWidth + 1,
    `users table should fit without horizontal scroll: ${JSON.stringify(usersLayout)}`
  );
  assert.ok(
    usersLayout.statusRight !== null && usersLayout.actionsLeft !== null && usersLayout.statusRight <= usersLayout.actionsLeft + 1,
    `users table columns overlap: ${JSON.stringify(usersLayout)}`
  );

  // ---------- 3b. New manager interactions regression ----------
  console.log("[3b] account menu, library URL filters, command palette, access & password UI");

  // Account menu opens the extracted password dialog and enforces the minimum length client-side.
  await page.goto(`${BASE}/library`, { waitUntil: "networkidle" });
  await page.getByRole("button", { name: "账号菜单" }).click();
  await page.getByRole("menuitem", { name: "修改密码" }).click();
  const pwDlg = page.locator(".el-dialog").filter({ hasText: "修改密码" });
  await pwDlg.waitFor({ state: "visible" });
  assert.equal(await pwDlg.getByPlaceholder("至少 8 位").count(), 1, "password dialog shows minimum length placeholder");
  const pwInputs = pwDlg.locator("input[type='password']");
  await pwInputs.nth(0).fill(ADMIN_PASS);
  await pwInputs.nth(1).fill("short");
  await pwInputs.nth(2).fill("short");
  await pwDlg.getByRole("button", { name: "保存新密码" }).click();
  await page.locator(".el-message").filter({ hasText: "密码至少需要 8 位" }).waitFor({ timeout: 5000 });
  assert.equal(await pwDlg.isVisible(), true, "short password keeps dialog open");
  await pwDlg.getByRole("button", { name: "取消" }).click();
  await pwDlg.waitFor({ state: "hidden", timeout: 10000 });
  await page.waitForFunction(
    () => !Array.from(document.querySelectorAll(".el-overlay")).some((el) => getComputedStyle(el).display !== "none"),
    null,
    { timeout: 10000 }
  );

  // Library search state survives a reload via URL query params.
  const searchInput = page.locator(".toolbar-search input");
  await searchInput.fill("Fixture MV");
  await page.waitForFunction(() => new URL(location.href).searchParams.get("q") === "Fixture MV");
  await page.reload({ waitUntil: "networkidle" });
  await page.waitForSelector(".game-card");
  assert.equal(await page.locator(".toolbar-search input").inputValue(), "Fixture MV", "library search restored from URL");
  assert.equal(await page.locator(".game-card").count(), 1, "filtered library restored from URL");
  await page.locator(".toolbar-search input").fill("");
  await page.waitForFunction(() => !new URL(location.href).searchParams.has("q"));

  // Command palette jumps to a game even if it opens before the game list request finishes.
  // Blur the search field first: Ctrl/Cmd+K must not hijack editing inputs.
  await page.locator(".toolbar-search input").evaluate((el) => el.blur());
  await page.keyboard.press("Control+k");
  await page.waitForSelector(".palette-panel");
  await page.locator(".palette-search input").fill("Fixture MZ");
  await page.locator(".palette-panel .palette-item").filter({ hasText: "Fixture MZ" }).waitFor({ timeout: 5000 });
  await page.keyboard.press("Enter");
  await page.waitForFunction((id) => location.pathname === `/games/${id}`, mz.id, { timeout: 10000 });
  await page.waitForSelector(".hero");

  // Create a regular player used by group and access regressions.
  const aliceRes = await req.post(BASE + "/api/v1/admin/users", {
    data: { username: "alice", password: "password123", role: "user" },
  });
  assert.equal(aliceRes.status(), 201, await aliceRes.text());
  const alice = (await aliceRes.json()).user;

  // User groups management UI: create a group, add alice, then grant it on a restricted game.
  await page.goto(`${BASE}/admin/groups`, { waitUntil: "networkidle" });
  await page.waitForSelector(".groups-panel");
  await page.locator(".page-head").getByRole("button", { name: "新建分组" }).click();
  const groupDlg = page.locator(".el-dialog").filter({ hasText: "新建用户分组" });
  await groupDlg.waitFor({ state: "visible" });
  await groupDlg.getByPlaceholder("例如：家人 / 联机小队").fill("CI Team");
  await groupDlg.getByPlaceholder("记录这个分组的用途或成员说明").fill("fixture group");
  await groupDlg.getByRole("button", { name: "保存" }).click();
  await page.locator(".el-message").filter({ hasText: "分组已创建" }).waitFor({ timeout: 10000 });
  const groupRow = page.locator(".groups-panel .el-table__row").filter({ hasText: "CI Team" });
  await groupRow.waitFor({ state: "visible" });
  await groupRow.getByRole("button", { name: "成员" }).click();
  const membersDlg = page.locator(".el-dialog").filter({ hasText: "管理分组成员" });
  await membersDlg.waitFor({ state: "visible" });
  await membersDlg.locator(".el-select__wrapper").click();
  await page.locator(".el-select-dropdown__item").filter({ hasText: "alice" }).first().click();
  await page.keyboard.press("Escape");
  await membersDlg.getByRole("button", { name: "保存成员" }).click();
  await page.locator(".el-message").filter({ hasText: "分组成员已更新" }).waitFor({ timeout: 10000 });
  await page.waitForFunction(() => (document.querySelector(".groups-panel")?.textContent || "").includes("1 名成员"));
  const groupsResp = await (await req.get(`${BASE}/api/v1/admin/groups`)).json();
  const ciGroup = groupsResp.groups.find((g) => g.name === "CI Team");
  assert.ok(ciGroup && ciGroup.member_ids.includes(alice.id), "group created with alice as member");
  console.log("  user groups UI OK");

  // Per-game access UI persists and restores selected players and groups.
  await page.goto(`${BASE}/games/${mz.id}`, { waitUntil: "networkidle" });
  await page.waitForSelector(".access-card");
  await page.locator(".access-card .el-radio-button").filter({ hasText: "指定玩家" }).click();
  const accessSelects = page.locator(".access-card .access-body .el-select__wrapper");
  await accessSelects.nth(0).click();
  await page.locator(".el-select-dropdown__item").filter({ hasText: "alice" }).first().click();
  await page.keyboard.press("Escape");
  await accessSelects.nth(1).click();
  await page.locator(".el-select-dropdown__item").filter({ hasText: "CI Team" }).first().click();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "保存访问权限" }).click();
  await page.locator(".el-message").filter({ hasText: "访问权限已更新" }).waitFor({ timeout: 10000 });
  let access = await (await req.get(`${BASE}/api/v1/admin/games/${mz.id}/access`)).json();
  assert.equal(access.access_mode, "restricted");
  assert.deepEqual(access.user_ids, [alice.id]);
  assert.deepEqual(access.group_ids, [ciGroup.id]);
  await page.reload({ waitUntil: "networkidle" });
  await page.waitForFunction(
    () => {
      const selects = [...document.querySelectorAll(".access-card .access-body .el-select__wrapper")];
      const text = selects.map((el) => el.textContent || "").join(" ");
      return text.includes("alice") && text.includes("CI Team");
    },
    null,
    { timeout: 5000 }
  );
  await page.locator(".access-card .el-radio-button").filter({ hasText: "所有玩家" }).click();
  await page.getByRole("button", { name: "保存访问权限" }).click();
  await page.locator(".el-message").filter({ hasText: "访问权限已更新" }).waitFor({ timeout: 10000 });
  access = await (await req.get(`${BASE}/api/v1/admin/games/${mz.id}/access`)).json();
  assert.equal(access.access_mode, "public");
  assert.deepEqual(access.user_ids, []);
  assert.deepEqual(access.group_ids, []);
  console.log("  new interactions OK");

  // Admin game list: access badges, filter, and quick public/restricted switch.
  await page.goto(`${BASE}/admin/games`, { waitUntil: "networkidle" });
  await page.waitForSelector(".games-panel .el-table__row");
  let mzRow = page.locator(".games-panel .el-table__body-wrapper .el-table__row").filter({ hasText: mz.name });
  await mzRow.waitFor({ state: "visible" });
  assert.ok((await mzRow.innerText()).includes("所有玩家"), "game row shows public access badge");
  await mzRow.getByRole("button", { name: "更多" }).click();
  await page.locator(".row-more-popover:visible").getByRole("button", { name: "设为受限" }).click();
  const restrictBox = page.locator(".el-message-box").filter({ hasText: "设为指定玩家" });
  await restrictBox.waitFor({ state: "visible" });
  await restrictBox.getByRole("button", { name: "继续" }).click();
  await page.locator(".el-message").filter({ hasText: "已将访问权限设为指定玩家" }).waitFor({ timeout: 10000 });
  await page.waitForFunction(
    (name) => {
      const rows = [...document.querySelectorAll(".games-panel .el-table__body-wrapper .el-table__row")];
      const row = rows.find((el) => (el.textContent || "").includes(name));
      return !!row && (row.textContent || "").includes("指定玩家");
    },
    mz.name,
    { timeout: 5000 }
  );
  await page.locator(".games-head-actions .el-radio-button").filter({ hasText: "指定玩家" }).click();
  await page.waitForFunction(() => document.querySelectorAll(".games-panel .el-table__body-wrapper .el-table__row").length === 1, null, {
    timeout: 5000,
  });
  await page.locator(".games-panel .el-radio-button").filter({ hasText: "所有玩家" }).click();
  await page.waitForFunction(() => document.querySelectorAll(".games-panel .el-table__body-wrapper .el-table__row").length === 1, null, {
    timeout: 5000,
  });
  await page.locator(".games-panel .el-radio-button").filter({ hasText: "全部" }).click();
  await page.waitForFunction(() => document.querySelectorAll(".games-panel .el-table__body-wrapper .el-table__row").length === 2, null, {
    timeout: 5000,
  });
  mzRow = page.locator(".games-panel .el-table__body-wrapper .el-table__row").filter({ hasText: mz.name });
  await mzRow.getByRole("button", { name: "更多" }).click();
  await page.locator(".row-more-popover:visible").getByRole("button", { name: "设为公开" }).click();
  const publicBox = page.locator(".el-message-box").filter({ hasText: "设为所有玩家" });
  await publicBox.waitFor({ state: "visible" });
  await publicBox.getByRole("button", { name: "继续" }).click();
  await page.locator(".el-message").filter({ hasText: "已将访问权限设为所有玩家" }).waitFor({ timeout: 10000 });
  access = await (await req.get(`${BASE}/api/v1/admin/games/${mz.id}/access`)).json();
  assert.equal(access.access_mode, "public");
  await page.locator(".games-head-actions .el-radio-button").filter({ hasText: "指定玩家" }).click();
  await page.locator(".games-panel").getByText("没有符合筛选条件的游戏").waitFor({ timeout: 5000 });
  await page.locator(".games-panel .state-box").getByRole("button", { name: "清除筛选" }).click();
  await page.waitForFunction(() => document.querySelectorAll(".games-panel .el-table__body-wrapper .el-table__row").length === 2, null, {
    timeout: 5000,
  });
  console.log("  admin game access actions OK");

  // Admin overview shows data-directory disk status and the storage page shows
  // the active credential-encryption key fingerprint.
  await page.goto(`${BASE}/admin/overview`, { waitUntil: "networkidle" });
  await page.waitForSelector(".overview-page .stat-card");
  const overviewText = await page.locator(".overview-page").innerText();
  assert.match(overviewText, /数据目录剩余/);
  await page.goto(`${BASE}/admin/storage`, { waitUntil: "networkidle" });
  await page.waitForSelector(".storage-page .key-line");
  const keyLine = await page.locator(".storage-page .key-line").innerText();
  assert.match(keyLine, /指纹 [0-9a-f]{16}/, `storage key line: ${keyLine}`);
  console.log("  admin overview disk + storage key UI OK");

  // ---------- 4. Path-mode game runtime + settings/storage ----------
  console.log("[4] path-mode game runtime UI");
  const gameContext = await browser.newContext({
    viewport: { width: 1024, height: 768 },
    hasTouch: true,
    isMobile: true,
    locale: "zh-CN",
  });
  const gameReq = gameContext.request;
  assert.equal(
    (await gameReq.post(BASE + "/api/v1/login", { data: { username: ADMIN_USER, password: ADMIN_PASS } })).status(),
    200,
    "game context login"
  );
  const launch = await gameReq.post(`${BASE}/launch/${mv.id}`, { maxRedirects: 0 });
  assert.equal(launch.status(), 303, "path-mode launch ticket");
  const enterUrl = new URL(launch.headers()["location"], BASE).toString();
  assert.ok(enterUrl.includes(`/play/${mv.key}/_rmo/enter`), `path-mode enter URL: ${enterUrl}`);

  const gp = await gameContext.newPage();
  const gameErrors = [];
  const assetRequests = [];
  const workerUrls = [];
  gp.on("dialog", (d) => d.accept().catch(() => {}));
  gp.on("pageerror", (e) => gameErrors.push(e.message));
  gp.on("worker", (w) => workerUrls.push(w.url()));
  gp.on("request", (r) => {
    if (r.url().includes("/img/pixel.png")) assetRequests.push(r.url());
  });
  await gp.goto(enterUrl, { waitUntil: "domcontentloaded" });
  await gp.waitForFunction(
    () => {
      const R = window.__RMO__;
      if (!R || typeof R.status !== "function") return false;
      const state = R.status().state;
      return state === "synced" || state === "paused";
    },
    null,
    { timeout: 20000 }
  );
  const boot = await gp.evaluate(() => ({
    base: window.__RMO__.boot.base,
    apiBase: window.__RMO__.boot.apiBase,
    engine: window.__RMO__.boot.game.engine,
  }));
  assert.equal(boot.base, `/play/${mv.key}`);
  assert.equal(boot.apiBase, `/play/${mv.key}/_rmo/api`);
  assert.equal(boot.engine, "mv");

  // Server-rewritten CSS root-absolute url(/img/...) resolves under the game base.
  const bg = await gp.evaluate(() => getComputedStyle(document.querySelector(".fixture-bg")).backgroundImage);
  assert.ok(bg.includes(`/play/${mv.key}/img/pixel.png`), `CSS background rewritten: ${bg}`);
  assert.ok(
    assetRequests.some((u) => new URL(u).pathname === `/play/${mv.key}/img/pixel.png`),
    "browser requested prefixed root-absolute CSS asset"
  );

  // Missing asset directories return 204 (no 404 console noise for fs probes).
  const missingDirStatus = await gp.evaluate(async () => {
    const res = await fetch(window.__RMO__.boot.apiBase + "/assets?dir=__rmo_missing_dir__", { credentials: "same-origin" });
    return res.status;
  });
  assert.equal(missingDirStatus, 204, "missing asset dir probe returns 204");

  // Runtime fetch wrapper rewrites root-absolute game asset requests.
  const sysResp = await gp.evaluate(async () => {
    const r = await fetch("/data/System.json");
    return { status: r.status, text: await r.text() };
  });
  assert.equal(sysResp.status, 200, "runtime fetch root-absolute asset");
  assert.match(sysResp.text, /Fixture MV/);

  // Touch UI gear + settings panel with storage usage, debug keys and global defaults.
  await gp.waitForFunction(() => !!document.querySelector("#rmo-sync-host")?.shadowRoot?.querySelector(".gear"), null, { timeout: 10000 });
  assert.equal(await gp.locator("#rmo-sync-host .rmo-touch").count(), 1, "touch controls rendered");
  await gp.locator("#rmo-sync-host .gear").click();
  await gp.waitForSelector("#rmo-sync-host .backdrop.show .modal", { timeout: 5000 });
  // Sticky top-right close button works without scrolling to the bottom.
  const closeTop = gp.locator('#rmo-sync-host button[data-action="close-top"]');
  assert.equal(await closeTop.isVisible(), true, "settings top close button visible");
  await gp.evaluate(() => {
    const modal = document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".modal");
    modal.scrollTop = modal.scrollHeight;
  });
  const closeVisibleAfterScroll = await closeTop.evaluate((el) => {
    const modal = el.closest(".modal");
    const r = el.getBoundingClientRect();
    const m = modal.getBoundingClientRect();
    return r.top >= m.top - 1 && r.bottom <= m.bottom + 1 && r.width > 0;
  });
  assert.equal(closeVisibleAfterScroll, true, "settings top close button stays visible after scrolling");
  await closeTop.click();
  await gp.waitForFunction(() => !document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".backdrop.show"), null, {
    timeout: 5000,
  });
  await gp.locator("#rmo-sync-host .gear").click();
  await gp.waitForSelector("#rmo-sync-host .backdrop.show .modal", { timeout: 5000 });
  await gp.locator('#rmo-sync-host button[data-tab="sync"]').click();
  await gp.waitForSelector('#rmo-sync-host .panel[data-panel="sync"]:not([hidden])', { timeout: 5000 });
  await gp.waitForFunction(
    () => {
      const el = document.querySelector("#rmo-sync-host")?.shadowRoot?.querySelector('.modal .status[data-field="status"]');
      return /存档同步|Save sync/.test(el?.textContent || "");
    },
    null,
    { timeout: 5000 }
  );
  const statusText = await gp.locator('#rmo-sync-host .modal .status[data-field="status"]').innerText();
  assert.match(statusText, /存档同步|Save sync/);
  assert.match(statusText, /插件存储|Plugin storage/);
  assert.match(statusText, /\d+\/\d+ (项|entries)/, `storage count/limit: ${statusText}`);
  assert.match(statusText, /\/\s*\d+(\.\d+)?\s*(B|KB|MB)/, `storage bytes/limit: ${statusText}`);
  await gp.locator('#rmo-sync-host button[data-tab="general"]').click();
  await gp.waitForSelector('#rmo-sync-host .panel[data-panel="general"]:not([hidden])', { timeout: 5000 });
  await gp.locator('#rmo-sync-host input[data-field="showDebugKeys"]').check();
  await gp.locator('#rmo-sync-host input[data-field="saveGlobal"]').check();
  await gp.locator('#rmo-sync-host button[data-action="save"]').click();
  await gp.waitForFunction(() => window.__RMO__.prefs.prefs.showDebugKeys === true, null, { timeout: 5000 });
  await gp.waitForFunction(() => window.__RMO__.prefs.globalPrefs?.showDebugKeys === true, null, { timeout: 5000 });
  const debugVisible = await gp.evaluate(() => {
    const sr = document.querySelector("#rmo-sync-host").shadowRoot;
    const debug = sr.querySelector(".rmo-touch .debug");
    return !!debug && debug.classList.contains("show-debug") && sr.querySelectorAll(".rmo-touch .debug .debug-key").length === 2;
  });
  assert.equal(debugVisible, true, "F5/F8 debug keys shown after saving global defaults");

  // Preset export fills the textarea with versioned JSON.
  await gp.locator("#rmo-sync-host .gear").click();
  await gp.waitForSelector("#rmo-sync-host .backdrop.show .modal", { timeout: 5000 });
  await gp.locator('#rmo-sync-host button[data-tab="sync"]').click();
  await gp.waitForSelector('#rmo-sync-host .panel[data-panel="sync"]:not([hidden])', { timeout: 5000 });
  await gp.locator('#rmo-sync-host button[data-action="export-preset"]').click();
  const presetText = await gp.locator('#rmo-sync-host textarea[data-field="preset"]').inputValue();
  const preset = JSON.parse(presetText);
  assert.equal(preset.format, "rmo-runtime-preset");
  assert.equal(preset.prefs.showDebugKeys, true);
  await gp.locator('#rmo-sync-host button[data-action="cancel"]').click();

  // Cheat menu has its own floating button (touch-friendly), not inside settings.
  const cheatEnabled = await gp.evaluate(() => !!(window.__RMO__ && window.__RMO__.boot && window.__RMO__.boot.cheat));
  assert.equal(await gp.locator('#rmo-sync-host button[data-action="cheat"]').count(), 0, "no cheat action inside settings modal");
  if (cheatEnabled) {
    await gp.waitForFunction(
      () => {
        const root = document.querySelector("#rmo-sync-host")?.shadowRoot;
        const fab = root?.querySelector(".cheat-fab");
        return !!fab && getComputedStyle(fab).display !== "none";
      },
      null,
      { timeout: 15000 }
    );
    await gp.locator("#rmo-sync-host .cheat-fab").click();
    await gp.waitForFunction(() => !!document.querySelector(".cheat-window, .v-overlay--active"), null, { timeout: 5000 });
  } else {
    console.log("  bundled cheat assets were not built; skipping cheat button assertions");
    const fabHidden = await gp.evaluate(() => {
      const root = document.querySelector("#rmo-sync-host")?.shadowRoot;
      const fab = root?.querySelector(".cheat-fab");
      return !fab || getComputedStyle(fab).display === "none";
    });
    assert.equal(fabHidden, true, "cheat button stays hidden when cheat UI is disabled or unavailable");
  }

  // Plugin localStorage entry is synced to the server under the path-mode API.
  await gp.evaluate(() => localStorage.setItem("ci_plugin_key", "ci-value"));
  await gp.waitForFunction(() => window.__RMO__.storageSyncer.status().entries >= 1, null, { timeout: 12000 });
  const stored = await gp.evaluate(async () => {
    const res = await fetch(window.__RMO__.boot.apiBase + "/storage", { credentials: "same-origin" });
    return res.json();
  });
  const entry = (stored.entries || []).find((e) => e.key === "ls:ci_plugin_key");
  assert.ok(entry && entry.value === "ci-value", "plugin storage synced to server");

  // worker_threads + virtual fs runs in a real parallel Web Worker: reads game
  // assets, writes a save (forwarded to the main thread) and reports online.
  console.log("[5] parallel worker_threads virtual fs + fallback diagnostic");
  const parallel = await gp.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const { Worker } = window.require("worker_threads");
        const w = new Worker("/rpg/www/js/fs_worker.js", { workerData: { a: 20, b: 22, tag: "e2e" } });
        let message = null;
        let workerError = null;
        w.on("message", (m) => {
          message = m;
        });
        w.on("error", (e) => {
          workerError = String((e && e.message) || e);
        });
        w.on("exit", (code) => resolve({ message, workerError, code }));
        setTimeout(() => reject(new Error("parallel fs worker timeout")), 15000);
      })
  );
  assert.equal(parallel.workerError, null, `parallel worker error: ${parallel.workerError}`);
  assert.equal(parallel.code, 0, "parallel worker exited cleanly");
  assert.deepEqual(parallel.message, { title: "Fixture MV", tag: "e2e", sum: 42, extra: "core" });
  assert.ok(
    workerUrls.some((u) => u.includes("/_rmo/worker.js")),
    `parallel worker URL not observed: ${workerUrls.join(", ")}`
  );
  const expectedWorkerSave = "parallel-worker-save:Fixture MV:e2e";
  await gp.waitForFunction(
    (expected) => {
      try {
        return window.__RMO__.fs.readFileSync("/rpg/www/save/worker-result.rpgsave", "utf8") === expected;
      } catch {
        return false;
      }
    },
    expectedWorkerSave,
    { timeout: 10000 }
  );
  const syncedWorkerSave = await gp.evaluate(async (expected) => {
    const deadline = Date.now() + 10000;
    while (Date.now() < deadline) {
      const res = await fetch(window.__RMO__.boot.apiBase + "/files/worker-result.rpgsave", {
        credentials: "same-origin",
      });
      if (res.ok && (await res.text()) === expected) return true;
      await new Promise((r) => setTimeout(r, 100));
    }
    return false;
  }, expectedWorkerSave);
  assert.equal(syncedWorkerSave, true, "parallel worker save synced to the server");
  console.log("  parallel fs worker + save sync OK");

  // ESM worker scripts (static import/export and import.meta) run in parallel too.
  const esmWorker = await gp.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const { Worker } = window.require("worker_threads");
        const w = new Worker("/rpg/www/js/esm_worker.mjs", { workerData: { n: 21 } });
        let message = null;
        let workerError = null;
        w.on("message", (m) => {
          message = m;
        });
        w.on("error", (e) => {
          workerError = String((e && e.message) || e);
        });
        w.on("exit", (code) => resolve({ message, workerError, code }));
        setTimeout(() => reject(new Error("esm worker timeout")), 10000);
      })
  );
  assert.equal(esmWorker.workerError, null, `esm worker error: ${esmWorker.workerError}`);
  assert.equal(esmWorker.code, 0, "esm worker exited cleanly");
  assert.deepEqual(esmWorker.message, {
    esm: true,
    value: 84,
    filename: "/rpg/www/js/esm_worker.mjs",
    dirname: "/rpg/www/js",
    url: "file:///rpg/www/js/esm_worker.mjs",
  });
  console.log("  parallel ESM worker OK");

  // A script needing an unsupported Node module still falls back to the main
  // thread and reports a user-visible compatibility diagnostic.
  const workersBeforeFallback = workerUrls.length;
  const fallback = await gp.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const { Worker } = window.require("worker_threads");
        const w = new Worker("/rpg/www/js/fallback_worker.js");
        let message = null;
        let workerError = null;
        w.on("message", (m) => {
          message = m;
        });
        w.on("error", (e) => {
          workerError = String((e && e.message) || e);
        });
        w.on("exit", (code) => resolve({ message, workerError, code }));
        setTimeout(() => reject(new Error("fallback worker timeout")), 10000);
      })
  );
  assert.equal(fallback.workerError, null, `fallback worker error: ${fallback.workerError}`);
  assert.equal(fallback.code, 0, "fallback worker exited cleanly");
  assert.deepEqual(fallback.message, { fallback: true, moduleType: "object" });
  assert.equal(workerUrls.length, workersBeforeFallback, "unsupported script did not spawn a parallel worker");
  await gp.evaluate(() => window.__RMO__.diagnostics.flush());
  let fallbackEventFound = false;
  for (let i = 0; i < 30 && !fallbackEventFound; i++) {
    const eventsRes = await req.get(`${BASE}/api/v1/admin/games/${mv.id}/events?limit=50`);
    assert.equal(eventsRes.status(), 200, "read runtime diagnostics");
    const eventsBody = await eventsRes.json();
    fallbackEventFound = (eventsBody.events || []).some(
      (ev) =>
        typeof ev.message === "string" && ev.message.includes("worker_threads 回退到主线程协作执行") && ev.message.includes("child_process")
    );
    if (!fallbackEventFound) await new Promise((r) => setTimeout(r, 200));
  }
  assert.equal(fallbackEventFound, true, "worker fallback diagnostic recorded on server");
  console.log("  worker fallback diagnostic OK");

  assert.deepEqual(gameErrors, [], `game page errors: ${gameErrors.join("; ")}`);
  assert.deepEqual(pageErrors, [], `manager page errors: ${pageErrors.join("; ")}`);
  await gameContext.close();
  await context.close();
  console.log("synthetic fixture browser E2E OK");
}

try {
  await main();
} catch (err) {
  console.error("FIXTURE BROWSER E2E FAILED:", err);
  if (logs) console.error(logs.slice(-4000));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close().catch(() => {});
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
