// Tablet regression: responsive manager layout + touch gamepad overlay on MV/MZ.
// Target a running server on :8090 with admin/admin12345 and one MV + one MZ game.
import path from "node:path";
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, SHOTS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8090");

async function main() {
  const browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({
    viewport: { width: 1024, height: 768 },
    hasTouch: true,
    isMobile: true,
    deviceScaleFactor: 1,
  });
  const req = context.request;
  await apiLogin(req, { base: BASE });
  const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "need one MV and one MZ game");

  const page = await context.newPage();
  page.on("dialog", (d) => d.accept().catch(() => {}));
  page.on("pageerror", (e) => console.log("[manager pageerror]", e.message));

  // ---------- 1. Manager layout on tablet sizes ----------
  for (const [w, h, label] of [
    [1024, 768, "landscape"],
    [768, 1024, "portrait"],
  ]) {
    await page.setViewportSize({ width: w, height: h });
    await page.goto(BASE + "/library", { waitUntil: "networkidle" });
    await page.waitForSelector(".game-card");
    await page.waitForTimeout(700);
    const lib = await page.evaluate(() => {
      const cards = [...document.querySelectorAll(".game-card")].map((el) => el.getBoundingClientRect());
      return {
        innerWidth: innerWidth,
        innerHeight: innerHeight,
        scrollWidth: document.documentElement.scrollWidth,
        coarse: matchMedia("(pointer: coarse)").matches,
        cards: cards.length,
        cardRects: cards.slice(0, 3).map((r) => [Math.round(r.left), Math.round(r.top), Math.round(r.width), Math.round(r.height)]),
        cols: new Set(cards.map((r) => Math.round(r.left))).size,
        playH: Math.round(document.querySelector(".play-btn").getBoundingClientRect().height),
        navVisible: !!document.querySelector(".nav-link"),
      };
    });
    console.log(`[manager ${label} ${w}x${h}]`, JSON.stringify(lib));
    assert.equal(lib.innerWidth, w, "viewport meta should give device width");
    assert.ok(lib.scrollWidth <= w + 1, `library overflows horizontally: ${lib.scrollWidth} > ${w}`);
    assert.ok(lib.cols >= 2, "library should show at least 2 columns on tablets");
    assert.ok(lib.coarse, "tablet emulation should report coarse pointer");
    await page.screenshot({ path: path.join(SHOTS, `rmo-tablet-library-${label}.png`), fullPage: true });

    await page.goto(`${BASE}/games/${mv.id}`, { waitUntil: "networkidle" });
    await page.waitForSelector(".hero");
    await page.waitForTimeout(400);
    const detail = await page.evaluate(() => ({
      innerWidth,
      scrollWidth: document.documentElement.scrollWidth,
      heroWidth: Math.round(document.querySelector(".hero").getBoundingClientRect().width),
      tableWidth: Math.round(document.querySelector(".el-table")?.getBoundingClientRect().width || 0),
      statCols: new Set([...document.querySelectorAll(".stat-card")].map((e) => Math.round(e.getBoundingClientRect().left))).size,
    }));
    console.log(`[detail ${label}]`, JSON.stringify(detail));
    assert.ok(detail.scrollWidth <= w + 1, `detail overflows horizontally: ${detail.scrollWidth} > ${w}`);
    await page.screenshot({ path: path.join(SHOTS, `rmo-tablet-detail-${label}.png`), fullPage: true });

    await page.goto(`${BASE}/admin/games`, { waitUntil: "networkidle" });
    await page.waitForSelector(".games-panel");
    await page.waitForTimeout(300);
    const admin = await page.evaluate(() => ({
      innerWidth,
      scrollWidth: document.documentElement.scrollWidth,
      tableWidth: Math.round(document.querySelector(".games-panel .el-table")?.getBoundingClientRect().width || 0),
    }));
    console.log(`[admin-games ${label}]`, JSON.stringify(admin));
    assert.ok(admin.scrollWidth <= w + 1, `admin games overflows horizontally: ${admin.scrollWidth} > ${w}`);
    await page.screenshot({ path: path.join(SHOTS, `rmo-tablet-admin-games-${label}.png`), fullPage: true });
  }

  // ---------- 2. Touch gamepad on MV and MZ ----------
  async function openGame(gameId) {
    const res = await req.post(`${BASE}/launch/${gameId}`, { maxRedirects: 0 });
    assert.equal(res.status(), 303, "launch ticket");
    const gp = await context.newPage();
    gp.on("dialog", (d) => d.accept().catch(() => {}));
    await gp.goto(res.headers()["location"], { waitUntil: "domcontentloaded" });
    await gp.waitForFunction(() => !!window.__RMO__, null, { timeout: 20000 });
    await gp.waitForFunction(
      () => {
        const e = window.__RMO__?.boot?.game?.engine;
        if (typeof Input === "undefined" || typeof StorageManager === "undefined") return false;
        return e === "mv" ? typeof StorageManager.save === "function" : typeof StorageManager.saveObject === "function";
      },
      null,
      { timeout: 25000 }
    );
    // Input state only exists after Scene_Boot initialized the Input module.
    await gp.waitForFunction(
      () =>
        typeof SceneManager !== "undefined" &&
        SceneManager._scene &&
        typeof Input !== "undefined" &&
        Input._currentState &&
        typeof Input._currentState === "object",
      null,
      { timeout: 25000 }
    );
    // The bundled cheat plugin is injected on load; wait until its idle layer
    // has been marked click-through so pointer hit-testing is representative.
    await gp.waitForFunction(() => !!document.querySelector('#app[data-rmo-cheat-idle="1"]'), null, { timeout: 15000 });
    return gp;
  }

  async function keyState(gp, kc) {
    // RPG Maker stores Input state by logical button name (ok/cancel/escape/...).
    return gp.evaluate((k) => {
      const name = Input.keyMapper[k];
      return !!(name && Input._currentState[name]);
    }, kc);
  }

  for (const game of [mv, mz]) {
    console.log(`\n[gamepad ${game.engine}] ${game.name}`);
    const gp = await openGame(game.id);
    await gp.waitForFunction(() => window.__RMO__.status().state === "synced", null, { timeout: 15000 });

    const meta = await gp.evaluate(() => {
      const host = document.querySelector("#rmo-sync-host");
      const sr = host.shadowRoot;
      const layer = sr.querySelector(".rmo-touch");
      const toggle = sr.querySelector(".rmo-touch-toggle");
      const pill = sr.querySelector(".pill").getBoundingClientRect();
      const pad = layer.querySelector(".pad")?.getBoundingClientRect();
      const actions = layer.querySelector(".actions")?.getBoundingClientRect();
      const aRect = layer.querySelector(".actions .a").getBoundingClientRect();
      const hit = document.elementFromPoint(aRect.left + aRect.width / 2, aRect.top + aRect.height / 2);
      return {
        hitId: hit?.id || hit?.tagName || null,
        innerWidth,
        innerHeight,
        coarse: matchMedia("(pointer: coarse)").matches,
        viewportMeta: document.querySelector('meta[name="viewport"]')?.getAttribute("content"),
        layerHidden: layer.classList.contains("hidden"),
        dataTouch: host.dataset.touch,
        toggleVisible: !!toggle && toggle.getBoundingClientRect().width > 0,
        pill: { top: Math.round(pill.top), bottom: Math.round(innerHeight - pill.bottom), right: Math.round(innerWidth - pill.right) },
        pad: pad ? { left: Math.round(pad.left), bottom: Math.round(innerHeight - pad.bottom), w: Math.round(pad.width) } : null,
        actions: actions
          ? {
              right: Math.round(innerWidth - actions.right),
              bottom: Math.round(innerHeight - actions.bottom),
              w: Math.round(actions.width),
            }
          : null,
        onScreen: !!document.querySelector("#rmo-sync-host"),
      };
    });
    console.log("  layout:", JSON.stringify(meta));
    assert.ok(meta.coarse, "game should see coarse pointer");
    assert.ok(
      meta.viewportMeta && meta.viewportMeta.includes("width=device-width") && meta.viewportMeta.includes("viewport-fit=cover"),
      "game viewport meta normalized"
    );
    assert.equal(meta.layerHidden, false, "touch controls should show by default on tablet");
    assert.equal(meta.dataTouch, "1");
    assert.ok(meta.toggleVisible, "touch controls toggle should be visible");
    assert.ok(meta.pill.top < 80, "sync pill moved to top when gamepad is visible");
    assert.ok(meta.pad && meta.pad.left >= 0 && meta.pad.w > 100, "dpad in viewport");
    assert.ok(meta.actions && meta.actions.right >= 0 && meta.actions.w > 150, "action pad in viewport");
    assert.equal(meta.hitId, "rmo-sync-host", "touch buttons must sit above the game canvas (hit testing)");

    // Cheat menu touch controls must synthesize clicks even though the game binds
    // a document touchstart handler that calls preventDefault() over the canvas.
    const cheatFab = gp.locator("#rmo-sync-host .cheat-fab");
    await cheatFab.waitFor({ state: "visible", timeout: 15000 });
    await cheatFab.tap();
    await gp.waitForSelector("#cheat-modal", { state: "visible", timeout: 10000 });
    await gp.locator("#cheat-modal .cheat-window-action--close").tap();
    await gp.waitForFunction(() => !document.querySelector("#cheat-modal"), null, { timeout: 5000 });
    console.log("  cheat menu touch tap OK");

    const btn = (cls) => gp.locator(`#rmo-sync-host .rmo-touch .tbtn.${cls}`);
    const down = (cls, id) =>
      btn(cls).dispatchEvent("pointerdown", {
        pointerId: id,
        pointerType: "touch",
        isPrimary: true,
        bubbles: true,
        cancelable: true,
        button: 0,
        buttons: 1,
        clientX: 20,
        clientY: 20,
      });
    const up = (cls, id) =>
      btn(cls).dispatchEvent("pointerup", {
        pointerId: id,
        pointerType: "touch",
        isPrimary: true,
        bubbles: true,
        cancelable: true,
        button: 0,
        buttons: 0,
        clientX: 20,
        clientY: 20,
      });

    const mapping = [
      ["a", 90],
      ["b", 88],
      ["menu", 27],
      ["shift", 16],
      ["up", 38],
      ["down", 40],
      ["left", 37],
      ["right", 39],
    ];
    for (const [cls, kc] of mapping) {
      await down(cls, 10 + kc);
      assert.equal(await keyState(gp, kc), true, `${cls} (${kc}) should be held after pointerdown`);
      assert.ok(await btn(cls).evaluate((el) => el.classList.contains("pressed")), `${cls} pressed style`);
      await up(cls, 10 + kc);
      assert.equal(await keyState(gp, kc), false, `${cls} (${kc}) should be released after pointerup`);
      assert.equal(await btn(cls).evaluate((el) => el.classList.contains("pressed")), false, `${cls} pressed style removed`);
    }
    console.log("  all 8 buttons map to Input state OK");

    // Multi-touch: hold direction + dash simultaneously, then release one at a time.
    await down("right", 201);
    await down("shift", 202);
    assert.equal(await keyState(gp, 39), true, "right held in multi-touch");
    assert.equal(await keyState(gp, 16), true, "shift held in multi-touch");
    await up("right", 201);
    assert.equal(await keyState(gp, 39), false, "right released independently");
    assert.equal(await keyState(gp, 16), true, "shift still held");
    await up("shift", 202);
    assert.equal(await keyState(gp, 16), false, "shift released");
    console.log("  multi-touch hold OK");

    // Window blur releases stuck keys.
    await down("left", 301);
    assert.equal(await keyState(gp, 37), true);
    await gp.evaluate(() => window.dispatchEvent(new Event("blur")));
    assert.equal(await keyState(gp, 37), false, "blur should release held keys");
    await up("left", 301);
    console.log("  blur release OK");

    if (game.engine === "mv") {
      await gp.screenshot({ path: path.join(SHOTS, "rmo-tablet-game-mv.png") });
      // Portrait tablet: controls still fit and the rotate hint appears.
      await gp.setViewportSize({ width: 768, height: 1024 });
      await gp.waitForTimeout(700);
      const portrait = await gp.evaluate(() => {
        const sr = document.querySelector("#rmo-sync-host").shadowRoot;
        const rect = (sel) => {
          const r = sr.querySelector(sel).getBoundingClientRect();
          return {
            left: Math.round(r.left),
            top: Math.round(r.top),
            right: Math.round(innerWidth - r.right),
            bottom: Math.round(innerHeight - r.bottom),
            w: Math.round(r.width),
          };
        };
        return {
          innerWidth,
          innerHeight,
          pad: rect(".pad"),
          actions: rect(".actions"),
          toggle: rect(".rmo-touch-toggle"),
          pill: rect(".pill"),
          rotateHint: getComputedStyle(sr.querySelector(".rotate-hint")).display !== "none",
        };
      });
      console.log("  portrait layout:", JSON.stringify(portrait));
      assert.equal(portrait.innerWidth, 768, "portrait viewport width");
      assert.ok(portrait.pad.left >= 0 && portrait.pad.bottom >= 0, "dpad fits in portrait");
      assert.ok(portrait.actions.right >= 0 && portrait.actions.bottom >= 0, "actions fit in portrait");
      assert.ok(portrait.toggle.bottom >= 0, "toggle fits in portrait");
      assert.ok(portrait.rotateHint, "portrait rotate hint visible");
      await gp.screenshot({ path: path.join(SHOTS, "rmo-tablet-game-mv-portrait.png") });
      await gp.setViewportSize({ width: 1024, height: 768 });
      await gp.waitForTimeout(500);
    } else {
      await gp.screenshot({ path: path.join(SHOTS, "rmo-tablet-game-mz.png") });
    }

    // Toggle off → hidden + persisted; reload → still hidden; toggle back on.
    await gp.locator("#rmo-sync-host .rmo-touch-toggle").click();
    const hidden = await gp.evaluate(() => {
      const host = document.querySelector("#rmo-sync-host");
      const sr = host.shadowRoot;
      return {
        hidden: sr.querySelector(".rmo-touch").classList.contains("hidden"),
        dataTouch: host.dataset.touch,
        stored: localStorage.getItem("__rmo_touch_controls__"),
        pillBottom: Math.round(innerHeight - sr.querySelector(".pill").getBoundingClientRect().bottom),
      };
    });
    assert.equal(hidden.hidden, true, "controls hidden after toggle");
    assert.equal(hidden.dataTouch, "0");
    assert.equal(hidden.stored, "0");
    assert.ok(hidden.pillBottom < 80, "sync pill returns to bottom-right when gamepad hidden");
    console.log("  toggle off + persistence stored OK");

    if (game.engine === "mv") {
      await gp.reload({ waitUntil: "domcontentloaded" });
      await gp.waitForFunction(
        () => {
          const R = window.__RMO__;
          return R && typeof Input !== "undefined" && typeof StorageManager !== "undefined" && typeof StorageManager.save === "function";
        },
        null,
        { timeout: 25000 }
      );
      const afterReload = await gp.evaluate(() => {
        const host = document.querySelector("#rmo-sync-host");
        return {
          hidden: host.shadowRoot.querySelector(".rmo-touch").classList.contains("hidden"),
          dataTouch: host.dataset.touch,
          toggleVisible: host.shadowRoot.querySelector(".rmo-touch-toggle").getBoundingClientRect().width > 0,
        };
      });
      assert.equal(afterReload.hidden, true, "hidden preference persists across reload");
      assert.equal(afterReload.dataTouch, "0");
      assert.ok(afterReload.toggleVisible, "toggle remains available to re-enable controls");
      await gp.locator("#rmo-sync-host .rmo-touch-toggle").click();
      assert.equal(await gp.evaluate(() => document.querySelector("#rmo-sync-host").dataset.touch), "1");
      console.log("  reload persistence + re-enable OK");
    }
    await gp.close();
  }

  await context.close();
  await browser.close();
  console.log("\nTABLET CHECKS PASSED");
}

main().catch((e) => {
  console.error("TABLET CHECKS FAILED:", e);
  process.exit(1);
});
