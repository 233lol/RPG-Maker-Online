// Feature regression: local (desktop) save import, slot/summary extraction and
// PWA assets/service worker. Defaults to a server on :8090 with admin/admin12345.
import { chromium } from "playwright-core";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import crypto from "node:crypto";
import assert from "node:assert/strict";

const BASE = process.env.RMO_BASE || "http://localhost:8090";
const SHOTS = process.env.RMO_SHOTS || os.tmpdir();
const MV_DIR = process.env.RMO_MV_DIR || "C:\\Users\\fjf\\Desktop\\game\\CallGate\\www\\save";
const MZ_DIR =
  process.env.RMO_MZ_DIR || "C:\\Users\\fjf\\Desktop\\game\\Chronicles of Pleasure with Monster Girls in Another World-1.00\\save";
const executablePath =
  process.env.RMO_BROWSER ||
  ["C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Google/Chrome/Application/chrome.exe"].find((p) => fs.existsSync(p));

function dirHashes(dir) {
  const out = {};
  if (!fs.existsSync(dir)) return out;
  for (const f of fs.readdirSync(dir)) {
    const p = path.join(dir, f);
    if (fs.statSync(p).isFile()) out[f] = crypto.createHash("sha256").update(fs.readFileSync(p)).digest("hex");
  }
  return out;
}

async function main() {
  if (!executablePath) throw new Error("No Chromium-based browser found; set RMO_BROWSER");
  const mvBefore = dirHashes(MV_DIR);
  const mzBefore = dirHashes(MZ_DIR);
  const browser = await chromium.launch({ executablePath, headless: process.env.RMO_HEADLESS !== "0" });
  const context = await browser.newContext({ viewport: { width: 1360, height: 900 } });
  const req = context.request;
  assert.equal((await req.post(BASE + "/api/v1/login", { data: { username: "admin", password: "admin12345" } })).status(), 200);
  const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "need MV and MZ games");
  const page = await context.newPage();
  page.on("dialog", (d) => d.accept().catch(() => {}));
  page.on("pageerror", (e) => console.log("[pageerror]", e.message));

  async function clearActiveSaves(gameId) {
    const list = (await (await req.get(`${BASE}/api/v1/games/${gameId}/saves`)).json()).saves || [];
    for (const s of list) {
      if (!s.deleted) {
        const res = await req.delete(`${BASE}/api/v1/games/${gameId}/saves/${s.id}`);
        assert.equal(res.status(), 200, `clear save ${s.name}`);
      }
    }
  }

  // ---------- 1. MV: import original desktop save directory through the UI ----------
  console.log("[1] MV local import via UI + slot summaries");
  await clearActiveSaves(mv.id);
  await page.goto(`${BASE}/games/${mv.id}`, { waitUntil: "networkidle" });
  await page.waitForSelector(".hero");
  assert.ok(await page.getByRole("button", { name: "导入原目录存档" }).isVisible(), "admin import button visible");
  await page.getByRole("button", { name: "导入原目录存档" }).click();
  await page.getByRole("button", { name: "开始导入" }).click();
  await page.waitForFunction(() => [...document.querySelectorAll(".el-message")].some((e) => e.textContent.includes("原目录存档处理完成")), null, { timeout: 20000 });
  await page.waitForFunction(() => document.querySelectorAll(".saves-panel .el-table__row").length >= 8, null, { timeout: 15000 });
  const mvText = await page.locator(".saves-panel").innerText();
  for (const want of ["槽位 1", "槽位 2", "游玩 00:"]) assert.ok(mvText.includes(want), `MV saves panel should show ${want}`);
  await page.waitForTimeout(400);
  await page.screenshot({ path: path.join(SHOTS, "rmo-feature-mv-summary.png"), fullPage: true });

  const mvDetail = await (await req.get(`${BASE}/api/v1/games/${mv.id}`)).json();
  const mvSaves = mvDetail.saves;
  for (const n of ["achievements.rpgsave", "common.rpgsave", "config.rpgsave", "file1.rpgsave", "file2.rpgsave", "filehcg_unlock_data.rpgsave", "filenumClicker.rpgsave", "global.rpgsave"]) {
    assert.ok(mvSaves.some((s) => s.name === n && !s.deleted), `MV local save ${n} imported`);
  }
  const mv1 = mvSaves.find((s) => s.name === "file1.rpgsave");
  console.log("  MV file1 summary:", JSON.stringify({ kind: mv1.kind, slot: mv1.slot, playtime: mv1.playtime, location: mv1.location, characters: mv1.characters, timestamp: mv1.timestamp }));
  assert.equal(mv1.kind, "slot");
  assert.equal(mv1.slot, 1);
  assert.match(mv1.playtime || "", /^\d{2}:\d{2}:\d{2}$/);
  assert.ok(mv1.location && mv1.location.length > 0, "MV location extracted from MapInfos");
  assert.ok(mv1.characters && mv1.characters.length >= 1, "MV party members extracted");
  assert.ok(mv1.timestamp > 1600000000, "MV timestamp from global info");
  assert.equal(mvSaves.find((s) => s.name === "config.rpgsave").kind, "config");
  assert.equal(mvSaves.find((s) => s.name === "global.rpgsave").kind, "global");
  const mvAgain = await (await req.post(`${BASE}/api/v1/admin/games/${mv.id}/import-local-saves`)).json();
  assert.equal(mvAgain.imported.length, 0, "second MV import imports nothing");
  assert.ok(mvAgain.unchanged.length >= 8, "second MV import reports unchanged files");
  console.log("  MV import/unchanged OK:", mvAgain.imported.length, mvAgain.unchanged.length);

  // ---------- 2. MZ: import via API, verify summaries + skipped file ----------
  console.log("[2] MZ local import + summaries");
  await clearActiveSaves(mz.id);
  const mzRes = await req.post(`${BASE}/api/v1/admin/games/${mz.id}/import-local-saves`);
  assert.equal(mzRes.status(), 200);
  const mzImport = await mzRes.json();
  console.log("  MZ import:", JSON.stringify({ imported: mzImport.imported, unchanged: mzImport.unchanged, skipped: mzImport.skipped.map((s) => s.name) }));
  assert.equal(mzImport.imported.length, 3);
  assert.ok(mzImport.skipped.some((s) => s.name === "Telegram@smzmj"), "invalid filename skipped");
  const mzSaves = (await (await req.get(`${BASE}/api/v1/games/${mz.id}`)).json()).saves;
  const mz0 = mzSaves.find((s) => s.name === "file0.rmmzsave");
  console.log("  MZ file0 summary:", JSON.stringify({ kind: mz0.kind, slot: mz0.slot, playtime: mz0.playtime, location: mz0.location, characters: mz0.characters, timestamp: mz0.timestamp }));
  assert.equal(mz0.kind, "slot");
  assert.equal(mz0.slot, 0);
  assert.equal(mz0.playtime, "00:02:49");
  assert.ok(mz0.location && mz0.location.length > 0, "MZ location extracted");
  assert.ok(mz0.characters && mz0.characters.length >= 1, "MZ party extracted");
  assert.ok(mz0.timestamp > 1700000000, "MZ timestamp from global");
  await page.goto(`${BASE}/games/${mz.id}`, { waitUntil: "networkidle" });
  await page.waitForSelector(".saves-panel .el-table__row");
  const mzText = await page.locator(".saves-panel").innerText();
  assert.ok(mzText.includes("槽位 0") && mzText.includes("00:02:49"), "MZ detail page shows slot summary");
  await page.waitForTimeout(300);
  await page.screenshot({ path: path.join(SHOTS, "rmo-feature-mz-summary.png"), fullPage: true });

  // Original desktop save files must be byte-for-byte untouched.
  assert.deepEqual(dirHashes(MV_DIR), mvBefore, "MV original save directory unchanged");
  assert.deepEqual(dirHashes(MZ_DIR), mzBefore, "MZ original save directory unchanged");
  console.log("  original directories untouched");

  // ---------- 3. PWA assets + offline manager shell ----------
  console.log("[3] PWA manifest / icons / service worker");
  const manifestResp = await req.get(BASE + "/manifest.webmanifest");
  assert.equal(manifestResp.status(), 200);
  assert.ok((manifestResp.headers()["content-type"] || "").includes("application/manifest+json"), "manifest MIME type");
  const manifest = await manifestResp.json();
  assert.equal(manifest.name, "RPG Maker Online");
  assert.ok(Array.isArray(manifest.display_override), "manifest display_override");
  assert.ok(manifest.display_override.includes("fullscreen"), "installed PWA launches fullscreen (avoids Chrome Android fullscreen toast)");
  assert.ok(manifest.icons.length >= 3);
  for (const icon of manifest.icons) {
    const r = await req.get(BASE + icon.src);
    assert.equal(r.status(), 200, `icon ${icon.src}`);
    assert.ok((r.headers()["content-type"] || "").includes("image/png"), `icon ${icon.src} content-type`);
    assert.ok((await r.body()).length > 500, `icon ${icon.src} non-empty`);
  }
  const swResp = await req.get(BASE + "/sw.js");
  assert.equal(swResp.status(), 200);
  assert.ok((swResp.headers()["content-type"] || "").includes("javascript"), "sw.js content-type");
  assert.ok((await swResp.text()).includes("rmo-shell-v1"));

  await page.goto(BASE + "/library", { waitUntil: "networkidle" });
  assert.equal(await page.locator('link[rel="manifest"]').getAttribute("href"), "/manifest.webmanifest");
  const swReady = await page.evaluate(async () => {
    if (!("serviceWorker" in navigator)) return { supported: false };
    const reg = await Promise.race([navigator.serviceWorker.ready, new Promise((r) => setTimeout(() => r(null), 8000))]);
    if (!reg) return { supported: true, ready: false };
    if (!navigator.serviceWorker.controller) {
      await new Promise((resolve) => {
        const done = () => resolve(undefined);
        navigator.serviceWorker.addEventListener("controllerchange", done, { once: true });
        setTimeout(done, 4000);
      });
    }
    return { supported: true, ready: true, scope: reg.scope, active: reg.active?.state, controlled: !!navigator.serviceWorker.controller };
  });
  console.log("  service worker:", JSON.stringify(swReady));
  assert.ok(swReady.ready, "service worker ready");
  assert.equal(swReady.active, "activated");

  if (swReady.controlled) {
    // Reload online so the controlled SW can cache the hashed assets, then go offline.
    await page.reload({ waitUntil: "networkidle" });
    await page.waitForTimeout(500);
    const cached = await page.evaluate(async () => {
      const keys = await caches.keys();
      const cache = await caches.open("rmo-shell-v1-static");
      return { keys, staticCount: (await cache.keys()).length };
    });
    console.log("  caches:", JSON.stringify(cached));
    assert.ok(cached.keys.some((k) => k.startsWith("rmo-shell-v1")), "precache created");
    await context.setOffline(true);
    try {
      await page.reload({ waitUntil: "domcontentloaded", timeout: 15000 });
      await page.waitForTimeout(600);
      const offlineText = await page.locator("body").innerText();
      assert.ok(offlineText.includes("RPG Maker Online"), "offline manager shell rendered");
      console.log("  offline shell served by service worker OK");
    } finally {
      await context.setOffline(false);
    }
  } else {
    console.log("  warning: SW not controlling page; skipping offline shell check");
  }

  await browser.close();
  console.log("\nFEATURE CHECKS PASSED");
}

main().catch((e) => {
  console.error("FEATURE CHECKS FAILED:", e);
  process.exit(1);
});
