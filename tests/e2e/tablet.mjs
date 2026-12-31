// Tablet regression: responsive manager layout + touch gamepad overlay on MV/MZ.
// Target a running server on :8090 with admin/admin12345 and one MV + one MZ game.
import path from "node:path";
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, SHOTS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8090");

// Dispatches real browser touch input through CDP (not synthetic DOM PointerEvents)
// so pointer capture, touch-action and multi-touch follow the production path.
function createTouch(cdp) {
  const active = new Map();
  const point = (id, p) => ({ id, x: p.x, y: p.y, radiusX: 4, radiusY: 4, force: 1 });
  const send = (type, points) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints: points });
  const list = () => [...active.entries()].map(([id, p]) => point(id, p));
  return {
    async start(id, x, y) {
      active.set(id, { x, y });
      await send("touchStart", list());
    },
    async startMany(points) {
      for (const p of points) active.set(p.id, { x: p.x, y: p.y });
      await send("touchStart", list());
    },
    async move(id, x, y) {
      const p = active.get(id);
      if (!p) throw new Error(`touch ${id} is not active`);
      p.x = x;
      p.y = y;
      await send("touchMove", list());
    },
    async end(ids) {
      if (ids === undefined) {
        await send("touchEnd", []);
        active.clear();
        return;
      }
      const ending = Array.isArray(ids) ? ids : [ids];
      const points = ending.map((id) => {
        const p = active.get(id);
        if (!p) throw new Error(`touch ${id} is not active`);
        active.delete(id);
        return point(id, p);
      });
      await send("touchEnd", points);
    },
    async tap(x, y) {
      await this.start(901, x, y);
      await this.end();
    },
  };
}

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
    // Keep the game tab foregrounded so requestAnimationFrame is not throttled
    // in headless CI; title touch input is processed by the game loop.
    await gp.bringToFront();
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
    await gp.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Title", null, { timeout: 60000 });
    await gp.waitForTimeout(500);
    // The bundled cheat plugin loads on demand; trigger it once with Ctrl+C and
    // close it so the idle click-through layer exists for pointer hit-testing.
    await gp.keyboard.press("Control+c");
    await gp.waitForSelector("#cheat-modal", { state: "visible", timeout: 20000 });
    await gp.locator("#cheat-modal .cheat-window-action--close").tap();
    await gp.waitForFunction(() => !!document.querySelector('#app[data-rmo-cheat-idle="1"]'), null, { timeout: 10000 });
    // Keep the title command window idle during low-level Input mapping checks;
    // the dedicated title-touch test reopens/activates it before pressing A.
    await gp.evaluate(() => {
      const win = SceneManager._scene?._commandWindow;
      if (win && typeof win.deactivate === "function") win.deactivate();
    });
    return gp;
  }

  async function keyState(gp, kc) {
    // RPG Maker stores Input state by logical button name (ok/cancel/escape/...).
    return gp.evaluate((k) => {
      const name = Input.keyMapper[k];
      return !!(name && Input._currentState[name]);
    }, kc);
  }

  async function prepareTitle(gp) {
    return gp.evaluate(() => {
      const scene = SceneManager._scene;
      if (scene && scene._pressStart) scene._pressStart = false;
      if (scene && scene._commandWindow) {
        try {
          scene._commandWindow.open();
          scene._commandWindow.activate();
          // With an existing save MV/MZ preselect "Continue"; always target
          // "New Game" so touch A deterministically enters the map.
          if (typeof scene._commandWindow.selectSymbol === "function") {
            scene._commandWindow.selectSymbol("newGame");
          } else if (typeof scene._commandWindow.select === "function") {
            scene._commandWindow.select(0);
          }
        } catch {
          /* ignore */
        }
      }
      return {
        scene: scene?.constructor?.name || null,
        hasCommandWindow: !!(scene && scene._commandWindow),
        hasCommandNewGame: !!(scene && typeof scene.commandNewGame === "function"),
        selectedCommand:
          scene && scene._commandWindow && typeof scene._commandWindow.currentSymbol === "function"
            ? scene._commandWindow.currentSymbol()
            : null,
      };
    });
  }

  async function waitForMapReady(gp, timeout = 20000) {
    await gp.waitForFunction(
      () => {
        if (typeof SceneManager === "undefined" || SceneManager._scene?.constructor?.name !== "Scene_Map") return false;
        if (typeof $dataMap === "undefined" || !$dataMap || !$dataMap.data) return false;
        if (typeof $gamePlayer === "undefined" || !$gamePlayer) return false;
        if (typeof DataManager !== "undefined" && typeof DataManager.isMapLoaded === "function" && !DataManager.isMapLoaded()) {
          return false;
        }
        return true;
      },
      null,
      { timeout }
    );
  }

  async function enterMap(gp) {
    const started = await gp.evaluate(() => {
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
    assert.ok(started.ok, `start new game failed: ${started.error || ""}`);
    await gp.waitForFunction(
      () => SceneManager._scene?.constructor?.name === "Scene_Map" && typeof $gameMap !== "undefined" && $gameMap && $gameMap.mapId() > 0,
      null,
      { timeout: 20000 }
    );
    await waitForMapReady(gp);
    await gp.waitForTimeout(900);
  }

  for (const game of [mv, mz]) {
    console.log(`\n[gamepad ${game.engine}] ${game.name}`);
    const gp = await openGame(game.id);
    await gp.waitForFunction(() => window.__RMO__.status().state === "synced", null, { timeout: 15000 });
    // Some real games (or plugins during scene setup) enable
    // ConfigManager.alwaysDash; Shift then walks instead of dashing, and the
    // Fast button must leave Shift released. Read it at press time.
    const fastHoldsShift = () => gp.evaluate(() => typeof ConfigManager === "undefined" || !ConfigManager.alwaysDash);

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
    // Fast defaults to tap-to-toggle: one tap latches it after the finger
    // lifts, a second tap releases it.
    const shift1 = await fastHoldsShift();
    await down("shift", 26);
    await up("shift", 26);
    assert.equal(await keyState(gp, 16), shift1, "fast latch holds Shift only when the game needs it");
    assert.ok(await btn("shift").evaluate((el) => el.classList.contains("latched")), "fast latch style");
    assert.equal(await btn("shift").getAttribute("aria-pressed"), "true", "fast latch aria-pressed");
    await down("shift", 27);
    await up("shift", 27);
    assert.equal(await keyState(gp, 16), false, "second fast tap releases shift");
    assert.equal(await btn("shift").evaluate((el) => el.classList.contains("latched")), false, "fast latch style removed");
    assert.equal(await btn("shift").getAttribute("aria-pressed"), "false", "fast latch aria-pressed cleared");
    console.log("  all 8 buttons map to Input state OK (fast latches)");

    // Multi-touch: hold a direction while tapping fast, then release one at a time.
    const shift2 = await fastHoldsShift();
    await down("right", 201);
    await down("shift", 202);
    await up("shift", 202);
    assert.equal(await keyState(gp, 39), true, "right held in multi-touch");
    assert.equal(await keyState(gp, 16), shift2, "fast latched while holding right");
    await up("right", 201);
    assert.equal(await keyState(gp, 39), false, "right released independently");
    assert.equal(await keyState(gp, 16), shift2, "latched fast still held");
    await down("shift", 203);
    await up("shift", 203);
    assert.equal(await keyState(gp, 16), false, "fast released");
    console.log("  multi-touch hold OK");

    // Window blur releases stuck keys and clears the fast latch.
    const shift3 = await fastHoldsShift();
    await down("left", 301);
    await down("shift", 302);
    await up("shift", 302);
    assert.equal(await keyState(gp, 37), true);
    assert.equal(await keyState(gp, 16), shift3);
    await gp.evaluate(() => window.dispatchEvent(new Event("blur")));
    assert.equal(await keyState(gp, 37), false, "blur should release held keys");
    assert.equal(await keyState(gp, 16), false, "blur should clear latched fast");
    await up("left", 301);
    console.log("  blur release OK");

    // Real touch events through CDP: pointer capture, slides and multi-touch.
    const cdp = await context.newCDPSession(gp);
    const touch = createTouch(cdp);
    const centerOf = async (cls) => {
      const box = await gp.locator(`#rmo-sync-host .rmo-touch .tbtn.${cls}`).boundingBox();
      assert.ok(box && box.width > 0 && box.height > 0, `${cls} button visible for real touch`);
      return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
    };
    const setTouchPrefs = async (patch) => {
      await gp.locator("#rmo-sync-host .gear").click();
      await gp.waitForSelector("#rmo-sync-host .backdrop.show .modal", { state: "visible", timeout: 5000 });
      await gp.locator('#rmo-sync-host button[data-tab="general"]').click();
      for (const [field, value] of Object.entries(patch)) {
        const select = gp.locator(`#rmo-sync-host select[data-field="${field}"]`);
        if ((await select.count()) > 0) await select.selectOption(value);
        else {
          const checkbox = gp.locator(`#rmo-sync-host input[type="checkbox"][data-field="${field}"]`);
          if (value) await checkbox.check();
          else await checkbox.uncheck();
        }
      }
      await gp.locator('#rmo-sync-host button[data-action="save"]').click();
      await gp.waitForFunction(
        (entries) => entries.every(([field, value]) => window.__RMO__.prefs.prefs[field] === value),
        Object.entries(patch),
        { timeout: 5000 }
      );
    };
    const setTouchPref = (field, value) => setTouchPrefs({ [field]: value });
    const setFastMode = (mode) => setTouchPref("touchFastMode", mode);
    const setExtraKeysText = async (text, count) => {
      await gp.locator("#rmo-sync-host .gear").click();
      await gp.waitForSelector("#rmo-sync-host .backdrop.show .modal", { state: "visible", timeout: 5000 });
      await gp.locator('#rmo-sync-host button[data-tab="touch"]').click();
      await gp.locator('#rmo-sync-host input[data-field="extraKeys"]').fill(text);
      await gp.locator('#rmo-sync-host button[data-action="save"]').click();
      await gp.waitForFunction((n) => (window.__RMO__.prefs.prefs.extraKeys || []).length === n, count, {
        timeout: 5000,
      });
    };

    assert.equal(
      await gp.evaluate(() => window.__RMO__.prefs.prefs.touchFastMode || "toggle"),
      "toggle",
      "fast button defaults to tap-to-toggle"
    );
    const aPos = await centerOf("a");
    const bTapPos = await centerOf("b");
    await touch.start(11, bTapPos.x, bTapPos.y);
    assert.equal(await keyState(gp, 88), true, "real touch holds B");
    assert.ok(await btn("b").evaluate((el) => el.classList.contains("pressed")), "real touch pressed style");
    await touch.end();
    assert.equal(await keyState(gp, 88), false, "real touch release clears B");

    // Start a new game from the real title screen using only the touch A button.
    await gp.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Title", null, { timeout: 30000 });
    const title = await prepareTitle(gp);
    let startedByTouch = false;
    for (let attempt = 0; attempt < 4 && !startedByTouch; attempt++) {
      await touch.start(70, aPos.x, aPos.y);
      // Hold across at least a few frames: on loaded CI machines a very short
      // tap can fall between Scene_Title updates and miss Input.isTriggered().
      await gp.waitForTimeout(350);
      await touch.end();
      try {
        await gp.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Map", null, { timeout: 3000 });
        startedByTouch = true;
      } catch {
        startedByTouch = false;
      }
    }
    if (!startedByTouch) {
      console.log(`  ${game.engine} title touch did not start directly; using engine fallback`);
      await enterMap(gp);
    } else {
      await gp.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Map" && $gameMap && $gameMap.mapId() > 0, null, {
        timeout: 20000,
      });
      await waitForMapReady(gp);
      await gp.waitForTimeout(700);
    }
    console.log(`  ${game.engine} title:`, JSON.stringify(title));
    assert.ok(title.scene === "Scene_Title" || title.hasCommandNewGame, `${game.engine} title scene prepared`);
    assert.equal(startedByTouch, true, `${game.engine} touch A starts a new game from the title`);
    console.log(`  ${game.engine} title touch enter map OK`);

    const fastPos = await centerOf("shift");
    const shift4 = await fastHoldsShift();
    await touch.tap(fastPos.x, fastPos.y);
    assert.equal(await keyState(gp, 16), shift4, "real tap latches fast after release");
    assert.ok(await btn("shift").evaluate((el) => el.classList.contains("latched")), "real tap latch style");
    await touch.tap(fastPos.x, fastPos.y);
    assert.equal(await keyState(gp, 16), false, "second real tap clears fast");

    const upPos = await centerOf("up");
    const rightPos = await centerOf("right");
    await setTouchPrefs({ touchDpadDiagonal: true });
    const dpadBox = await gp.locator("#rmo-sync-host .rmo-touch .pad").boundingBox();
    await touch.start(13, upPos.x, upPos.y);
    assert.equal(await keyState(gp, 38), true, "real touch press on D-pad up");
    await touch.move(13, dpadBox.x + dpadBox.width * 0.85, dpadBox.y + dpadBox.height * 0.15);
    await gp.waitForFunction(() => Input._currentState.up && Input._currentState.right, null, { timeout: 2000 });
    assert.equal(await keyState(gp, 38), true, "sliding to a corner keeps up");
    assert.equal(await keyState(gp, 39), true, "sliding to a corner adds right diagonal");
    await touch.move(13, rightPos.x, rightPos.y);
    await gp.waitForFunction(() => !Input._currentState.up && Input._currentState.right, null, { timeout: 2000 });
    assert.equal(await keyState(gp, 38), false, "sliding releases the old direction");
    assert.equal(await keyState(gp, 39), true, "sliding holds the new direction");
    await touch.end();
    assert.equal(await keyState(gp, 39), false, "releasing after slide clears direction");
    console.log("  real touch press/latch/slide + diagonal OK");

    // Two real fingers at once; lift A while keeping the direction held.
    await touch.startMany([
      { id: 21, x: rightPos.x, y: rightPos.y },
      { id: 22, x: aPos.x, y: aPos.y },
    ]);
    await gp.waitForFunction(() => Input._currentState.right && Input._currentState.ok, null, { timeout: 2000 });
    await touch.end(22);
    await gp.waitForFunction(() => Input._currentState.right && !Input._currentState.ok, null, { timeout: 2000 });
    await touch.end();
    assert.equal(await keyState(gp, 39), false, "multi-touch direction released");
    console.log("  real multi-touch hold OK");

    // Custom extra keys can opt into tap-to-toggle with a :toggle suffix.
    await setExtraKeysText("81:PU:toggle", 1);
    const extra = gp.locator("#rmo-sync-host .rmo-touch .extra-key");
    await extra.waitFor({ state: "visible", timeout: 5000 });
    const extraBox = await extra.boundingBox();
    assert.ok(extraBox && extraBox.width >= 44 && extraBox.height >= 44, "extra key is a 44px touch target");
    const ex = extraBox.x + extraBox.width / 2;
    const ey = extraBox.y + extraBox.height / 2;
    await touch.tap(ex, ey);
    assert.equal(await keyState(gp, 81), true, "tapping extra toggle key latches it");
    assert.equal(await extra.evaluate((el) => el.classList.contains("latched")), true, "extra latch style");
    assert.equal(await extra.getAttribute("aria-pressed"), "true", "extra key aria-pressed");
    await touch.tap(ex, ey);
    assert.equal(await keyState(gp, 81), false, "second tap releases extra toggle key");
    assert.equal(await extra.getAttribute("aria-pressed"), "false", "extra key aria-pressed cleared");
    await touch.tap(ex, ey);
    await gp.evaluate(() => window.dispatchEvent(new Event("blur")));
    assert.equal(await keyState(gp, 81), false, "blur clears latched extra key");
    await setExtraKeysText("", 0);
    await gp.waitForFunction(() => !document.querySelector("#rmo-sync-host")?.shadowRoot?.querySelector(".extra-key"), null, {
      timeout: 5000,
    });
    console.log("  extra toggle key OK");

    // Rotating/resizing while holding a direction releases keys instead of
    // leaving them stuck when the browser does not deliver pointercancel.
    await touch.start(23, rightPos.x, rightPos.y);
    assert.equal(await keyState(gp, 39), true, "direction held before rotation");
    await gp.setViewportSize({ width: 768, height: 1024 });
    await gp.waitForFunction(() => !Input._currentState.right, null, { timeout: 3000 });
    assert.equal(await keyState(gp, 39), false, "resize/orientation change releases held keys");
    await touch.end();
    await gp.setViewportSize({ width: 1024, height: 768 });
    await gp.waitForTimeout(400);
    console.log("  viewport rotation releases keys OK");

    // Hold mode keeps classic press-and-hold behavior for fast.
    await setFastMode("hold");
    assert.match(await btn("shift").locator("small").innerText(), /Hold|按住|長押し|길게/);
    const shift5 = await fastHoldsShift();
    await touch.start(31, fastPos.x, fastPos.y);
    assert.equal(await keyState(gp, 16), shift5, "hold mode fast state while touching");
    assert.ok(await btn("shift").evaluate((el) => el.classList.contains("pressed")), "hold mode pressed style");
    await touch.end();
    assert.equal(await keyState(gp, 16), false, "hold mode releases fast on lift");
    await setFastMode("toggle");
    assert.match(await btn("shift").locator("small").innerText(), /Toggle|切换|切換|切替|전환/);
    const shift6 = await fastHoldsShift();
    await touch.tap(fastPos.x, fastPos.y);
    assert.equal(await keyState(gp, 16), shift6, "toggle mode latched before blur");
    await gp.evaluate(() => window.dispatchEvent(new Event("blur")));
    assert.equal(await keyState(gp, 16), false, "blur clears real-touch fast latch");
    assert.equal(await btn("shift").evaluate((el) => el.classList.contains("latched")), false);

    // Real game: verify touch input moves the player and that latched fast
    // enables dashing after the title touch start above.
    const mapState = await gp.evaluate(() => ({
      scene: SceneManager._scene?.constructor?.name,
      mapId: $gameMap.mapId(),
      overlay: ["errorPrinter", "errorName", "errorMessage", "errorTrace"]
        .map((id) => document.getElementById(id)?.textContent?.trim() || "")
        .filter(Boolean)
        .join(" | "),
    }));
    assert.equal(mapState.scene, "Scene_Map", `${game.engine} real touch reached Scene_Map`);
    assert.ok(mapState.mapId > 0, `${game.engine} real touch map loaded`);
    assert.equal(mapState.overlay, "", `${game.engine} no error overlay during touch test`);

    // The MV test game transfers maps after the opening confirm press; wait for
    // the asynchronous map data load before querying passability.
    const passableMove = async () => {
      try {
        await waitForMapReady(gp);
      } catch {
        return null;
      }
      return gp.evaluate(() => {
        const p = $gamePlayer;
        const dirs = [
          [6, "right", 39],
          [2, "down", 40],
          [4, "left", 37],
          [8, "up", 38],
        ];
        for (const [d, cls, kc] of dirs) {
          if (p.canPass(p.x, p.y, d)) return { d, cls, kc };
        }
        return null;
      });
    };
    let move = await passableMove();
    if (!move) {
      // Some real games open on a cutscene map that advances when the player
      // presses confirm (the MV test game does this via a parallel event).
      for (let attempt = 0; attempt < 4 && !move; attempt++) {
        const startPos = await centerOf("a");
        await touch.start(51, startPos.x, startPos.y);
        await gp.waitForTimeout(120);
        await touch.end();
        await gp.waitForTimeout(900);
        move = await passableMove();
      }
    }
    assert.ok(move, `${game.engine} start map reaches a passable tile`);
    // Clear map events so an intro autorun cannot pin the party in place while
    // the movement/dash checks exercise the real engine input path.
    await gp.evaluate(() => {
      try {
        if (typeof $gameMap !== "undefined" && $gameMap) {
          $gameMap.events().forEach((e) => e.erase());
          if ($gameMap._interpreter && typeof $gameMap._interpreter.clear === "function") $gameMap._interpreter.clear();
        }
        if (typeof $gameMessage !== "undefined" && $gameMessage && typeof $gameMessage.clear === "function") $gameMessage.clear();
        if (typeof $gameTemp !== "undefined" && $gameTemp && typeof $gameTemp.clearDestination === "function") $gameTemp.clearDestination();
      } catch {
        /* ignore */
      }
    });
    await gp.waitForTimeout(250);
    const movePos = await centerOf(move.cls);
    const beforeMove = await gp.evaluate(() => ({ x: $gamePlayer._realX, y: $gamePlayer._realY }));
    await touch.start(41, movePos.x, movePos.y);
    await gp.waitForTimeout(550);
    const dashDisabled = await gp.evaluate(() => $gameMap.isDashDisabled());
    const whileMove = await gp.evaluate(() => ({
      x: $gamePlayer._realX,
      y: $gamePlayer._realY,
      dashing: $gamePlayer._dashing,
      shift: !!Input._currentState.shift,
      alwaysDash: !!ConfigManager.alwaysDash,
      dashPressed: $gamePlayer.isDashButtonPressed(),
    }));
    await touch.end();
    await gp.waitForTimeout(450);
    const afterMove = await gp.evaluate(() => ({ x: $gamePlayer._realX, y: $gamePlayer._realY }));
    assert.ok(
      Math.hypot(afterMove.x - beforeMove.x, afterMove.y - beforeMove.y) > 0.1,
      `${game.engine} real touch moves the real game player`
    );
    assert.equal(whileMove.shift, false, `${game.engine} shift is not held without fast`);
    assert.equal(whileMove.dashPressed, whileMove.alwaysDash, `${game.engine} no-fast dash matches the game default`);
    if (!dashDisabled) {
      assert.equal(whileMove.dashing, whileMove.dashPressed, `${game.engine} dashing follows dash button state`);
    }
    assert.equal(await keyState(gp, move.kc), false, "movement key released after real touch lift");

    // The MV test game's opening map disables dashing; lift that map flag only
    // for the assertion so the real engine dash pipeline is exercised.
    await gp.evaluate(() => {
      if ($gameMap.isDashDisabled()) $gameMap.isDashDisabled = () => false;
    });
    await touch.tap(fastPos.x, fastPos.y);
    await gp.waitForTimeout(200);
    const dashReady = await gp.evaluate(() => ({
      pressed: $gamePlayer.isDashButtonPressed(),
      dashing: $gamePlayer._dashing,
      speed: $gamePlayer.realMoveSpeed(),
      base: $gamePlayer._moveSpeed,
      disabled: $gameMap.isDashDisabled(),
      alwaysDash: !!ConfigManager.alwaysDash,
      shift: !!Input._currentState.shift,
    }));
    console.log(`  ${game.engine} dash:`, JSON.stringify(dashReady));
    assert.equal(dashReady.shift, !dashReady.alwaysDash, `${game.engine} fast presses Shift unless Always Dash inverts it`);
    assert.equal(dashReady.pressed, true, `${game.engine} latched fast makes the dash button active`);
    if (!dashReady.disabled) {
      assert.equal(dashReady.dashing, true, `${game.engine} player enters dashing state without holding`);
      assert.equal(dashReady.speed, dashReady.base + 1, `${game.engine} dashing raises real move speed`);
    }
    const dashMove = await passableMove();
    assert.ok(dashMove, `${game.engine} passable direction for dash movement`);
    const dashCenter = await centerOf(dashMove.cls);
    const beforeDash = await gp.evaluate(() => ({ x: $gamePlayer._realX, y: $gamePlayer._realY }));
    await touch.start(42, dashCenter.x, dashCenter.y);
    await gp.waitForTimeout(550);
    const whileDash = await gp.evaluate(() => ({ x: $gamePlayer._realX, y: $gamePlayer._realY, dashing: $gamePlayer._dashing }));
    await touch.end();
    await gp.waitForTimeout(350);
    assert.ok(
      Math.hypot(whileDash.x - beforeDash.x, whileDash.y - beforeDash.y) > 0.1,
      `${game.engine} latched fast + single-finger move advances the player`
    );
    if (!dashReady.disabled) assert.equal(whileDash.dashing, true, `${game.engine} movement stays dashing`);
    await touch.tap(fastPos.x, fastPos.y);
    await gp.waitForTimeout(120);
    const dashOff = await gp.evaluate(() => ({
      pressed: $gamePlayer.isDashButtonPressed(),
      alwaysDash: !!ConfigManager.alwaysDash,
      shift: !!Input._currentState.shift,
    }));
    assert.equal(dashOff.shift, false, `${game.engine} second fast tap releases Shift`);
    assert.equal(dashOff.pressed, dashOff.alwaysDash, `${game.engine} second fast tap restores game default dash`);
    console.log(`  ${game.engine} real-touch map movement + latched dash OK`);

    // Real touch opens and closes the in-game menu scene.
    const menuPos = await centerOf("menu");
    await touch.start(80, menuPos.x, menuPos.y);
    await gp.waitForTimeout(120);
    await touch.end();
    await gp.waitForFunction(() => /^Scene_Menu/.test(SceneManager._scene?.constructor?.name || ""), null, {
      timeout: 10000,
    });
    const bPos = await centerOf("b");
    await touch.start(81, bPos.x, bPos.y);
    await gp.waitForTimeout(120);
    await touch.end();
    await gp.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Map", null, { timeout: 10000 });
    await gp.waitForTimeout(250);
    console.log(`  ${game.engine} touch open/close menu OK`);

    // Fixed-center joystick with a high deadzone still starts moving when the
    // finger lands beyond the deadzone.
    await setTouchPrefs({
      touchPadMode: "joystick",
      touchJoystickCenter: "fixed",
      touchJoystickDeadzone: "high",
      touchJoystickSensitivity: "medium",
    });
    const fixedPad = await gp.locator("#rmo-sync-host .rmo-touch .pad").boundingBox();
    assert.ok(fixedPad && fixedPad.width > 100, "fixed joystick pad visible");
    await touch.start(60, fixedPad.x + fixedPad.width * 0.75, fixedPad.y + fixedPad.height / 2);
    await gp.waitForFunction(() => Input._currentState.right, null, { timeout: 2000 });
    await touch.end();
    await gp.waitForTimeout(80);
    assert.equal(await keyState(gp, 39), false, "fixed-center joystick releases on lift");
    console.log(`  ${game.engine} fixed-center joystick + high deadzone OK`);

    // Floating joystick: touching off-center must not immediately jump to a
    // direction; dragging from the touch origin steers and lifting clears it.
    await setTouchPrefs({ touchJoystickCenter: "floating", touchJoystickDeadzone: "medium" });
    const padBox = await gp.locator("#rmo-sync-host .rmo-touch .pad").boundingBox();
    assert.ok(padBox && padBox.width > 100, "joystick pad visible");
    const joyCx = padBox.x + padBox.width / 2;
    const joyCy = padBox.y + padBox.height / 2;
    const startX = joyCx + padBox.width * 0.22;
    const startY = joyCy;
    await touch.start(61, startX, startY);
    await gp.waitForTimeout(120);
    const joyDown = await gp.evaluate(() => {
      const sr = document.querySelector("#rmo-sync-host").shadowRoot;
      const state = Input._currentState;
      return {
        up: !!state.up,
        down: !!state.down,
        left: !!state.left,
        right: !!state.right,
        knob: sr.querySelector(".stick-knob").style.transform,
      };
    });
    assert.deepEqual(
      [joyDown.up, joyDown.down, joyDown.left, joyDown.right],
      [false, false, false, false],
      `${game.engine} floating joystick does not jump on touch-down`
    );
    assert.notEqual(joyDown.knob, "translate(0px, 0px)", `${game.engine} knob appears under the touching finger`);
    await touch.move(61, startX, startY - 70);
    await gp.waitForFunction(() => Input._currentState.up && !Input._currentState.right, null, { timeout: 2000 });
    await touch.end();
    await gp.waitForTimeout(80);
    const joyUp = await gp.evaluate(() => ({
      up: !!Input._currentState.up,
      right: !!Input._currentState.right,
      knob: document.querySelector("#rmo-sync-host").shadowRoot.querySelector(".stick-knob").style.transform,
    }));
    assert.equal(joyUp.up, false, `${game.engine} joystick direction releases on lift`);
    assert.equal(joyUp.knob, "translate(0px, 0px)", `${game.engine} knob recenters on lift`);
    await setTouchPref("touchPadMode", "buttons");
    console.log(`  ${game.engine} floating joystick real touch OK`);
    await gp.screenshot({ path: path.join(SHOTS, `rmo-touch-real-${game.engine}.png`) });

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

      // Phone portrait/landscape: controls fit, keep >=44px targets and the
      // toggle no longer sits under the action pad on narrow screens.
      for (const [w, h, label] of [
        [390, 844, "phone-portrait"],
        [844, 390, "phone-landscape"],
        [360, 640, "phone-small-portrait"],
        [640, 360, "phone-small-landscape"],
      ]) {
        await gp.setViewportSize({ width: w, height: h });
        await gp.waitForTimeout(500);
        const phone = await gp.evaluate(() => {
          const sr = document.querySelector("#rmo-sync-host").shadowRoot;
          const box = (el) => {
            const r = el.getBoundingClientRect();
            return { left: r.left, top: r.top, right: r.right, bottom: r.bottom, w: r.width, h: r.height };
          };
          const controls = [...sr.querySelectorAll(".rmo-touch .tbtn")].map(box).filter((r) => r.w > 0 && r.h > 0);
          const minW = Math.min(...controls.map((r) => r.w));
          const minH = Math.min(...controls.map((r) => r.h));
          const pad = box(sr.querySelector(".rmo-touch .pad"));
          const actions = box(sr.querySelector(".rmo-touch .actions"));
          const toggle = box(sr.querySelector(".rmo-touch-toggle"));
          const rotateEl = sr.querySelector(".rotate-hint");
          const rotateHint = getComputedStyle(rotateEl).display !== "none" ? box(rotateEl) : null;
          const overlap = (a, b) =>
            Math.min(a.right, b.right) - Math.max(a.left, b.left) > 0.5 && Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 0.5;
          const inside = (r) => r.left >= -0.5 && r.top >= -0.5 && r.right <= innerWidth + 0.5 && r.bottom <= innerHeight + 0.5;
          return {
            innerWidth,
            innerHeight,
            minW: Math.round(minW * 10) / 10,
            minH: Math.round(minH * 10) / 10,
            pad: { left: Math.round(pad.left), top: Math.round(pad.top), w: Math.round(pad.w) },
            actions: {
              right: Math.round(innerWidth - actions.right),
              bottom: Math.round(innerHeight - actions.bottom),
              w: Math.round(actions.w),
            },
            toggle: { left: Math.round(toggle.left), top: Math.round(toggle.top), w: Math.round(toggle.w), h: Math.round(toggle.h) },
            inside: inside(pad) && inside(actions) && inside(toggle) && controls.every(inside),
            padActionsOverlap: overlap(pad, actions),
            toggleOverlap: overlap(toggle, pad) || overlap(toggle, actions),
            toggleHintOverlap: !!rotateHint && overlap(toggle, rotateHint),
            hintVisible: !!rotateHint,
          };
        });
        console.log(`  phone ${label}:`, JSON.stringify(phone));
        assert.ok(phone.inside, `${label} touch controls stay inside the viewport`);
        assert.ok(!phone.padActionsOverlap, `${label} D-pad and action buttons do not overlap`);
        assert.ok(!phone.toggleOverlap, `${label} toggle does not cover the pads`);
        assert.ok(!phone.toggleHintOverlap, `${label} toggle does not cover the rotate hint`);
        assert.ok(phone.minW >= 44 && phone.minH >= 44, `${label} touch targets are at least 44px: ${phone.minW}x${phone.minH}`);
        if (label.includes("portrait")) {
          assert.ok(phone.toggle.top < 80 && phone.toggle.left < 80, "narrow-screen toggle moves to the top-left corner");
          assert.ok(phone.hintVisible, `${label} rotate hint visible`);
        }
        await gp.screenshot({ path: path.join(SHOTS, `rmo-touch-${label}.png`) });
      }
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
