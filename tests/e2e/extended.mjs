// Extended save-sync regression: persistence across relaunch, real engine saves,
// conflict detection/resolution, history restore and manager import/export.
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, USER, PASS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8080");
// Unique names per run keep the regression idempotent against an existing DB.
const RID = Math.floor(100 + Math.random() * 800);
const MV_SLOT = RID;
const MV_NAME = `file${RID}.rpgsave`;
const MZ_FILE = `file${RID}`;
const MZ_NAME = `${MZ_FILE}.rmmzsave`;
const CONF_FILE = `conf${RID}`;
const CONF_NAME = `${CONF_FILE}.rmmzsave`;
const IMP_NAME = `imported${RID}.rmmzsave`;

async function main() {
  const browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({ viewport: { width: 1280, height: 820 } });
  const req = context.request;
  await apiLogin(req, { base: BASE, username: USER, password: PASS });
  const gamesRes = await (await req.get(BASE + "/api/v1/games")).json();
  const mv = gamesRes.games.find((g) => g.engine === "mv");
  const mz = gamesRes.games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "need one MV and one MZ game registered");
  console.log("testing games:", { mv: mv.name, mz: mz.name });

  async function openGame(gameId) {
    const res = await req.post(`${BASE}/launch/${gameId}`, { maxRedirects: 0 });
    assert.equal(res.status(), 303, "launch ticket");
    const loc = res.headers()["location"];
    assert.ok(loc, "launch location");
    const page = await context.newPage();
    page.on("dialog", (d) => d.accept().catch(() => {}));
    await page.goto(loc, { waitUntil: "domcontentloaded" });
    await page.waitForFunction(() => !!window.__RMO__, null, { timeout: 20000 });
    await page.waitForFunction(
      () => {
        const e = window.__RMO__?.boot?.game?.engine;
        if (typeof StorageManager === "undefined") return false;
        return e === "mv" ? typeof StorageManager.save === "function" : typeof StorageManager.saveObject === "function";
      },
      null,
      { timeout: 25000 }
    );
    // Wait for Scene_Boot/Input initialization so saves happen against a booted game.
    await page.waitForFunction(
      () =>
        typeof SceneManager !== "undefined" &&
        SceneManager._scene &&
        typeof Input !== "undefined" &&
        Input._currentState &&
        typeof Input._currentState === "object",
      null,
      { timeout: 25000 }
    );
    return page;
  }

  async function waitSynced(page, timeout = 15000) {
    try {
      await page.waitForFunction(
        () => {
          const s = window.__RMO__?.status();
          return s && s.state === "synced" && s.pending === 0;
        },
        null,
        { timeout }
      );
    } catch (err) {
      const diag = await page.evaluate(() => ({
        status: window.__RMO__?.status(),
        files: window.__RMO__ ? [...window.__RMO__.vfs.files.keys()] : [],
        journal: Object.keys(localStorage).filter((k) => k.startsWith("__rmo_journal_v1__:")),
        cheat: window.__CHEAT_APPLIED__,
        idle: document.getElementById("app")?.getAttribute("data-rmo-cheat-idle") || null,
      }));
      throw new Error(`waitSynced timeout: ${JSON.stringify(diag)}`);
    }
  }

  async function saves(gameId) {
    const j = await (await req.get(`${BASE}/api/v1/games/${gameId}/saves`)).json();
    return j.saves || [];
  }

  async function saveMeta(gameId, name) {
    return (await saves(gameId)).find((s) => s.name === name);
  }

  // ---------- 1. engine save / relaunch / load (MV) ----------
  console.log("\n[1] MV engine save → relaunch → load");
  let p = await openGame(mv.id);
  await p.evaluate((slot) => {
    const payload = { marker: "mv-persist", stamp: Date.now(), blob: "x".repeat(30000) };
    StorageManager.save(slot, JSON.stringify(payload));
    window.__expected = payload;
  }, MV_SLOT);
  const expectedMv = await p.evaluate(() => window.__expected);
  await waitSynced(p);
  await p.close();
  assert.ok(await saveMeta(mv.id, MV_NAME), `${MV_NAME} stored in DB`);

  p = await openGame(mv.id);
  const gotMv = await p.evaluate((slot) => JSON.parse(StorageManager.load(slot)), MV_SLOT);
  await p.evaluate((slot) => StorageManager.remove(slot), MV_SLOT);
  await waitSynced(p);
  await p.close();
  assert.equal(gotMv.marker, expectedMv.marker);
  assert.equal(gotMv.stamp, expectedMv.stamp);
  assert.equal(gotMv.blob.length, 30000);
  assert.equal((await saveMeta(mv.id, MV_NAME)).deleted, true, "delete tombstone synced");
  console.log("  MV persistence + delete OK");

  // ---------- 2. MZ save / relaunch / load + manager history restore ----------
  console.log("\n[2] MZ engine save → relaunch → load; manager restores an older revision");
  p = await openGame(mz.id);
  await p.evaluate(async (name) => {
    await StorageManager.saveObject(name, { marker: "mz-v1", stamp: 111, blob: "a".repeat(12000) });
  }, MZ_FILE);
  await waitSynced(p);
  await p.evaluate(async (name) => {
    await StorageManager.saveObject(name, { marker: "mz-v2", stamp: 222 });
  }, MZ_FILE);
  await waitSynced(p);
  await p.close();
  const meta63 = await saveMeta(mz.id, MZ_NAME);
  assert.equal(meta63.version, 2, "version after second save");
  const revRes = await (await req.get(`${BASE}/api/v1/games/${mz.id}/saves/${meta63.id}/revisions`)).json();
  assert.ok(
    revRes.revisions.some((r) => r.version === 1),
    "revision v1 exists"
  );
  const restore = await req.post(`${BASE}/api/v1/games/${mz.id}/saves/${meta63.id}/restore`, { data: { version: 1 } });
  assert.equal(restore.status(), 200, "restore accepted");
  assert.equal((await restore.json()).save.version, 3, "restore creates version 3");
  p = await openGame(mz.id);
  const gotMz = await p.evaluate((name) => StorageManager.loadObject(name), MZ_FILE);
  assert.equal(gotMz.marker, "mz-v1", "older revision visible after relaunch");
  assert.equal(gotMz.blob.length, 12000);
  // manager download matches stored bytes
  const dl = await req.get(`${BASE}/api/v1/games/${mz.id}/saves/${meta63.id}/download`);
  assert.equal(dl.status(), 200);
  const dlBytes = await dl.body();
  const curMeta63 = await saveMeta(mz.id, MZ_NAME);
  assert.equal(dlBytes.length, curMeta63.size, "download size matches DB");
  const rev2dl = await req.get(`${BASE}/api/v1/games/${mz.id}/saves/${meta63.id}/revisions/2/download`);
  assert.equal((await rev2dl.body()).length, meta63.size, "historical revision v2 downloadable");
  await p.close();
  console.log("  MZ persistence + manager restore OK");

  // ---------- 3. multi-tab conflict + resolve with local overwrite ----------
  console.log("\n[3] Two tabs save the same new slot → conflict → overwrite with local");
  const a = await openGame(mz.id);
  const b = await openGame(mz.id);
  // Keep tab B on its boot snapshot while A uploads so B's save really uses
  // base version 0; otherwise the cross-tab BroadcastChannel pull can make B
  // adopt A's version first and turn the race into a normal overwrite.
  const blockPeerPull = (route) => (route.request().method() === "GET" ? route.abort() : route.continue());
  await b.route("**/_rmo/api/files", blockPeerPull);
  await a.evaluate(async (name) => StorageManager.saveObject(name, { marker: "tab-A", from: "A" }), CONF_FILE);
  await waitSynced(a);
  await b.evaluate(async (name) => StorageManager.saveObject(name, { marker: "tab-B", from: "B" }), CONF_FILE);
  await b.waitForFunction(() => window.__RMO__.status().state === "conflict", null, { timeout: 15000 });
  await b.unroute("**/_rmo/api/files", blockPeerPull);
  const cs = await b.evaluate(() => window.__RMO__.status());
  assert.equal(cs.conflict.name, CONF_NAME);
  assert.equal(cs.conflict.serverVersion, 1);
  // Games that write plugin storage on boot (e.g. Hitori) may also raise a
  // plugin-storage conflict dialog; keep the cloud value and dismiss it so it
  // cannot cover the save-conflict controls.
  for (let i = 0; i < 5; i++) {
    const dialog = b.locator("#rmo-sync-host .choice-backdrop");
    if (!(await dialog.count())) break;
    const label = (await dialog.getAttribute("aria-label")) || "";
    if (!/冲突|conflict/i.test(label)) break;
    await dialog.locator("button").first().click();
    await b.waitForTimeout(100);
  }
  const overwrite = b.locator("#rmo-sync-host .backdrop.show button.danger");
  await overwrite.waitFor({ state: "visible", timeout: 5000 });
  await overwrite.click();
  const confirm = b.locator("#rmo-sync-host .choice-backdrop button.danger");
  await confirm.waitFor({ state: "visible", timeout: 5000 });
  await confirm.click();
  await waitSynced(b);
  await b.waitForFunction(
    () => {
      const s = window.__RMO__.status();
      return s.state === "synced" && s.pending === 0 && !s.conflict;
    },
    null,
    { timeout: 15000 }
  );
  await a.close();
  await b.close();
  const meta64 = await saveMeta(mz.id, CONF_NAME);
  assert.equal(meta64.version, 2, "overwrite produced version 2");
  const c = await openGame(mz.id);
  const got64 = await c.evaluate((name) => StorageManager.loadObject(name), CONF_FILE);
  assert.equal(got64.marker, "tab-B");
  assert.equal(got64.from, "B");
  await c.close();
  console.log("  conflict detection + overwrite resolution OK");

  // ---------- 4. manager import / export / delete ----------
  console.log("\n[4] Manager import / export / delete");
  const srcMeta = await saveMeta(mz.id, MZ_NAME);
  const raw = await (await req.get(`${BASE}/api/v1/games/${mz.id}/saves/${srcMeta.id}/download`)).body();
  const imp = await req.post(`${BASE}/api/v1/games/${mz.id}/saves`, {
    multipart: { files: { name: IMP_NAME, mimeType: "application/octet-stream", buffer: raw } },
  });
  assert.equal(imp.status(), 200, "import accepted");
  const impMeta = await saveMeta(mz.id, IMP_NAME);
  assert.ok(impMeta && !impMeta.deleted, "imported save exists");
  const exp = await req.get(`${BASE}/api/v1/games/${mz.id}/saves/export`);
  assert.equal(exp.status(), 200);
  const zip = await exp.body();
  assert.ok(zip.length > 100 && zip[0] === 0x50 && zip[1] === 0x4b, "export is a zip");
  const del = await req.delete(`${BASE}/api/v1/games/${mz.id}/saves/${impMeta.id}`);
  assert.equal(del.status(), 200);
  assert.equal((await saveMeta(mz.id, IMP_NAME)).deleted, true);
  // restore deleted file from history
  const rr = await (await req.get(`${BASE}/api/v1/games/${mz.id}/saves/${impMeta.id}/revisions`)).json();
  const back = await req.post(`${BASE}/api/v1/games/${mz.id}/saves/${impMeta.id}/restore`, { data: { version: rr.revisions[0].version } });
  assert.equal(back.status(), 200);
  const after = await saveMeta(mz.id, IMP_NAME);
  assert.equal(after.deleted, false, "deleted save can be restored from revision");
  console.log("  import/export/delete/undelete OK");

  await context.close();
  await browser.close();
  console.log("\nALL EXTENDED E2E CHECKS PASSED");
}

main().catch((e) => {
  console.error("EXTENDED E2E FAILED:", e);
  process.exit(1);
});
