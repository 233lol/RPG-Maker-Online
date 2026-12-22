// Simulates a network outage followed by a page reload: the localStorage journal
// must replay the pending save and persist it once connectivity returns.
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin } from "./common.mjs";

const BASE = baseUrl("http://localhost:8080");
const browser = await launchBrowser();
const context = await browser.newContext();
const req = context.request;
await apiLogin(req, { base: BASE });
const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
const mz = games.find((g) => g.engine === "mz");
assert.ok(mz, "MZ game required");
const NAME = `journal${Math.floor(1000 + Math.random() * 8000)}`;
const FILE = `journal${Math.floor(1000 + Math.random() * 8000)}`.slice(0, -1) + Math.floor(Math.random() * 10);
const saveName = FILE;

const launch = await req.post(`${BASE}/launch/${mz.id}`, { maxRedirects: 0 });
const page = await context.newPage();
page.on("dialog", (d) => d.accept().catch(() => {}));
await page.goto(launch.headers()["location"], { waitUntil: "domcontentloaded" });
await page.waitForFunction(
  () => window.__RMO__ && typeof StorageManager !== "undefined" && typeof StorageManager.saveObject === "function",
  null,
  { timeout: 25000 }
);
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
await page.waitForFunction(() => window.__RMO__.status().state === "synced");

// Simulate offline: reject all runtime API requests inside this page.
await page.evaluate(() => {
  const realFetch = window.fetch.bind(window);
  window.fetch = (input, init) => {
    const url = typeof input === "string" ? input : input.url;
    if (url.includes("/_rmo/api/")) return Promise.reject(new TypeError("simulated offline"));
    return realFetch(input, init);
  };
});
await page.evaluate(
  async (n) => StorageManager.saveObject(n, { marker: "journal-recovered", stamp: 777, blob: "j".repeat(6000) }),
  saveName
);
await page.waitForFunction(() => window.__RMO__.status().state === "error", null, { timeout: 10000 });
const before = await page.evaluate(() => ({
  status: window.__RMO__.status(),
  journalKeys: Object.keys(localStorage).filter((k) => k.startsWith("__rmo_journal_v1__:")),
}));
console.log("offline status:", JSON.stringify(before.status), "journal keys:", before.journalKeys.length);
assert.ok(before.journalKeys.length >= 1, "journal entry written");
assert.equal(before.journalKeys[0], "__rmo_journal_v1__:" + saveName + ".rmmzsave");

// Reload: page scripts are restored (real fetch), journal is recovered synchronously at boot.
await page.reload({ waitUntil: "domcontentloaded" });
await page.waitForFunction(
  () => window.__RMO__ && typeof StorageManager !== "undefined" && typeof StorageManager.saveObject === "function",
  null,
  { timeout: 25000 }
);
await page.waitForFunction(
  () => {
    const s = window.__RMO__.status();
    return s.state === "synced" && s.pending === 0;
  },
  null,
  { timeout: 15000 }
);
const loaded = await page.evaluate((n) => StorageManager.loadObject(n), saveName);
assert.equal(loaded.marker, "journal-recovered");
assert.equal(loaded.stamp, 777);
assert.equal(loaded.blob.length, 6000);
const left = await page.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith("__rmo_journal_v1__:")));
assert.equal(left.length, 0, "journal cleared after ack");
const saves = (await (await req.get(`${BASE}/api/v1/games/${mz.id}/saves`)).json()).saves;
const meta = saves.find((s) => s.name === saveName + ".rmmzsave");
assert.ok(meta && !meta.deleted, "recovered save persisted in DB");
await page.close();
await browser.close();
console.log("JOURNAL RECOVERY CHECK PASSED");
