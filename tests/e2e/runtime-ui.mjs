// Runtime UI regression: settings panel status/actions, debug keys, touch layout
// dragging, sync pause/resume and immersive gear mode.
// Target a running server on :8090 with admin/admin12345 and at least one game.
import path from "node:path";
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, SHOTS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8090");

const HOST = "#rmo-sync-host";
const MODAL = `${HOST} .backdrop.show .modal`;

async function waitClosed(gp) {
  await gp.waitForSelector(`${HOST} .backdrop.show`, { state: "detached", timeout: 5000 }).catch(() => {});
}

async function openSettings(gp) {
  await gp.locator(`${HOST} .gear`).click();
  await gp.waitForSelector(MODAL, { state: "visible", timeout: 5000 });
}

async function selectTab(gp, name) {
  await gp.locator(`${HOST} button[data-tab="${name}"]`).click();
  await gp.waitForSelector(`${HOST} .panel[data-panel="${name}"]:not([hidden])`, { timeout: 5000 });
}

async function main() {
  const browser = await launchBrowser();
  const context = await browser.newContext({
    viewport: { width: 1024, height: 768 },
    hasTouch: true,
    isMobile: true,
    deviceScaleFactor: 1,
  });
  const req = context.request;
  await apiLogin(req, { base: BASE });
  const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
  const game = games.find((g) => g.engine === "mv") || games[0];
  assert.ok(game, "need at least one registered game");

  const res = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
  assert.equal(res.status(), 303, "launch ticket");
  const gp = await context.newPage();
  gp.on("dialog", (d) => d.accept().catch(() => {}));
  gp.on("pageerror", (e) => console.log("[game pageerror]", e.message));
  await gp.goto(res.headers()["location"], { waitUntil: "domcontentloaded" });
  await gp.waitForFunction(() => !!window.__RMO__, null, { timeout: 20000 });
  await gp.waitForFunction(() => window.__RMO__.status().state === "synced" || window.__RMO__.status().state === "paused", null, {
    timeout: 15000,
  });
  await gp.waitForSelector(HOST, { state: "attached", timeout: 15000 });

  // ---------- 1. Debug metrics API ----------
  const metrics = await gp.evaluate(() => window.__RMO__.metrics());
  console.log("[metrics]", JSON.stringify(metrics));
  assert.ok(metrics.version, "runtime version exposed");
  assert.equal(typeof metrics.bootMs, "number");
  assert.equal(typeof metrics.fps, "number");
  assert.equal(typeof metrics.pendingFiles, "number");

  // ---------- 2. Settings panel live status ----------
  await openSettings(gp);
  await selectTab(gp, "sync");
  await gp.waitForFunction(
    () => {
      const el = document.querySelector("#rmo-sync-host")?.shadowRoot?.querySelector('[data-field="status"]');
      return el && /存档同步|Save sync/.test(el.textContent || "");
    },
    null,
    { timeout: 10000 }
  );
  const statusText = await gp.locator(`${HOST} [data-field="status"]`).innerText();
  console.log("[status]", JSON.stringify(statusText));
  assert.match(statusText, /存档同步|Save sync/);
  assert.match(statusText, /插件存储|Plugin storage/);
  assert.match(statusText, /手柄|Gamepads/);
  await gp.locator(`${HOST} button[data-action="cancel"]`).click();
  await waitClosed(gp);

  // Reopening remembers the last tab (sync), then switch back to general.
  await openSettings(gp);
  const remembered = await gp.evaluate(() => {
    const sr = document.querySelector("#rmo-sync-host").shadowRoot;
    return {
      tab: sr.querySelector(".tab.active")?.dataset.tab,
      syncVisible: !sr.querySelector('.panel[data-panel="sync"]').hidden,
    };
  });
  assert.deepEqual(remembered, { tab: "sync", syncVisible: true }, "settings reopen on the last tab");
  await selectTab(gp, "general");

  // ---------- 3. Touch debug keys F5/F8 ----------
  await gp.locator(`${HOST} input[data-field="showDebugKeys"]`).check();
  await gp.locator(`${HOST} button[data-action="save"]`).click();
  await gp.waitForFunction(() => window.__RMO__.prefs.prefs.showDebugKeys === true, null, { timeout: 5000 });
  const debugVisible = await gp.evaluate(() => {
    const el = document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".rmo-touch .debug");
    return el && !el.classList.contains("hidden") && el.querySelectorAll(".tbtn").length === 2;
  });
  assert.equal(debugVisible, true, "F5/F8 debug keys shown");

  // ---------- 4. Touch layout edit / drag offsets ----------
  await openSettings(gp);
  await selectTab(gp, "sync");
  await gp.locator(`${HOST} button[data-action="edit-layout"]`).click();
  await gp.waitForFunction(
    () => document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".rmo-touch").classList.contains("editing"),
    null,
    { timeout: 5000 }
  );
  const box = await gp.locator(`${HOST} .rmo-touch .pad`).boundingBox();
  assert.ok(box && box.width > 80, "pad visible for dragging");
  await gp.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await gp.mouse.down();
  await gp.mouse.move(box.x + box.width / 2 + 60, box.y + box.height / 2 + 30, { steps: 6 });
  await gp.mouse.up();
  await gp.locator(`${HOST} .rmo-touch .edit-done`).click();
  const dragged = await gp.evaluate(() => ({
    editing: document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".rmo-touch").classList.contains("editing"),
    offset: window.__RMO__.prefs.prefs.touchPadOffset,
    tx: document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".rmo-touch .pad").style.getPropertyValue("--rmo-tx"),
  }));
  console.log("[drag]", JSON.stringify(dragged));
  assert.equal(dragged.editing, false);
  assert.ok(dragged.offset && dragged.offset.x > 20, "pad x offset persisted");
  assert.ok(dragged.tx.endsWith("px"));

  // ---------- 5. Pause / resume sync from settings + status pill ----------
  await openSettings(gp);
  await selectTab(gp, "sync");
  await gp.locator(`${HOST} button[data-action="pause"]`).click();
  await gp.waitForFunction(() => window.__RMO__.status().state === "paused", null, { timeout: 5000 });
  await gp.locator(`${HOST} button[data-action="cancel"]`).click();
  await waitClosed(gp);
  await gp.locator(`${HOST} .pill`).click();
  await gp.waitForFunction(() => window.__RMO__.status().state !== "paused", null, { timeout: 5000 });
  console.log("  sync pause/resume OK");

  // ---------- 6. Immersive hidden gear + corner triple tap ----------
  await openSettings(gp);
  await selectTab(gp, "general");
  await gp.locator(`${HOST} input[data-field="hideGear"]`).check();
  await gp.locator(`${HOST} button[data-action="save"]`).click();
  await gp.waitForFunction(() => window.__RMO__.prefs.prefs.hideGear === true, null, { timeout: 5000 });
  const hiddenClass = await gp.locator(`${HOST} .gear`).evaluate((el) => el.classList.contains("hidden-gear"));
  assert.equal(hiddenClass, true, "gear hidden in immersive mode");
  const vp = gp.viewportSize();
  for (let i = 0; i < 3; i++) {
    await gp.mouse.click(vp.width - 20, 20);
    await gp.waitForTimeout(80);
  }
  await gp.waitForSelector(MODAL, { state: "visible", timeout: 5000 });
  await gp.locator(`${HOST} input[data-field="hideGear"]`).uncheck();
  await gp.locator(`${HOST} button[data-action="save"]`).click();
  await gp.waitForFunction(() => window.__RMO__.prefs.prefs.hideGear !== true, null, { timeout: 5000 });
  assert.equal(await gp.locator(`${HOST} .gear`).evaluate((el) => el.classList.contains("hidden-gear")), false);
  console.log("  immersive gear restore OK");

  // ---------- 7. Reset defaults ----------
  await openSettings(gp);
  await selectTab(gp, "sync");
  await gp.locator(`${HOST} button[data-action="reset"]`).click();
  await gp.locator(`${HOST} .choice-backdrop button.danger`).click();
  await gp.waitForFunction(() => window.__RMO__.prefs.prefs.showDebugKeys !== true && !window.__RMO__.prefs.prefs.touchPadOffset?.x, null, {
    timeout: 5000,
  });
  const resetState = await gp.evaluate(() => window.__RMO__.prefs.prefs);
  console.log("[reset]", JSON.stringify(resetState));
  assert.ok(!resetState.hideGear && !resetState.showDebugKeys);

  await gp.screenshot({ path: path.join(SHOTS, "rmo-runtime-ui.png") });
  await context.close();
  await browser.close();
  console.log("\nRUNTIME UI CHECKS PASSED");
}

main().catch((e) => {
  console.error("RUNTIME UI CHECKS FAILED:", e);
  process.exit(1);
});
