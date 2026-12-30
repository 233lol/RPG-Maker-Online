// Real-game gameplay regression: starts a fresh new game from each real MV/MZ
// title screen, verifies the map scene/plugins load without errors or failed
// requests, then saves from the running map, reloads the game page and loads
// the cloud save back through the engine.
//
// Defaults to http://localhost:8080 with admin/admin12345 and one real MV and
// one real MZ game registered (real-games.mjs sets all of this automatically).
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, USER, PASS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8080");
const SLOT = 90;
const IGNORED_CONSOLE_ERRORS = [/Permissions policy violation: unload is not allowed/i];

function isExpectedConsoleError(text) {
  return IGNORED_CONSOLE_ERRORS.some((re) => re.test(text));
}

function watchPage(page) {
  const state = { consoleErrors: [], pageErrors: [], requestFailures: [] };
  page.on("dialog", (d) => d.accept().catch(() => {}));
  page.on("console", (m) => {
    if (m.type() === "error" && !isExpectedConsoleError(m.text())) state.consoleErrors.push(m.text());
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

async function waitForTitle(page, engine) {
  await page.waitForFunction(
    (e) => {
      if (!window.__RMO__ || typeof SceneManager === "undefined" || typeof DataManager === "undefined") return false;
      if (typeof $dataSystem === "undefined" || !$dataSystem) return false;
      if (typeof Input === "undefined" || !Input._currentState) return false;
      if (typeof StorageManager === "undefined") return false;
      if (e === "mv" ? typeof StorageManager.save !== "function" : typeof StorageManager.saveObject !== "function") return false;
      return SceneManager._scene?.constructor?.name === "Scene_Title";
    },
    engine,
    { timeout: 40000 }
  );
  // Let the title scene finish its fade-in and custom title setup.
  await page.waitForTimeout(500);
}

async function launchGame(req, context, game, label) {
  const launch = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
  assert.equal(launch.status(), 303, `${label} launch ticket status`);
  const location = launch.headers()["location"];
  assert.ok(location, `${label} launch redirect location`);
  const page = await context.newPage();
  const events = watchPage(page);
  await page.goto(new URL(location, BASE).href, { waitUntil: "domcontentloaded" });
  await waitForTitle(page, game.engine);
  return { page, events };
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

async function deleteSlotSave(req, gameId, name) {
  const detail = await (await req.get(`${BASE}/api/v1/games/${gameId}`)).json();
  const active = (detail.saves || []).filter((s) => s.name === name && !s.deleted);
  for (const save of active) {
    const res = await req.delete(`${BASE}/api/v1/games/${gameId}/saves/${save.id}`);
    assert.equal(res.status(), 200, `cleanup ${name} save`);
  }
}

async function checkGame(req, context, game) {
  const label = `${game.engine}:${game.name}`;
  const ext = game.engine === "mv" ? "rpgsave" : "rmmzsave";
  const saveName = `file${SLOT}.${ext}`;
  console.log(`\n[gameplay ${game.engine}] ${game.name}`);
  let page;
  let events;
  try {
    ({ page, events } = await launchGame(req, context, game, label));
    const title = await page.evaluate(() => ({
      scene: SceneManager._scene?.constructor?.name,
      canvas: [...document.querySelectorAll("canvas")].map((c) => ({ w: c.width, h: c.height })),
      activePlugins: typeof $plugins !== "undefined" ? $plugins.filter((p) => p && p.status).length : 0,
      startMapId: $dataSystem.startMapId,
      gameTitle: $dataSystem.gameTitle,
    }));
    console.log("  title:", JSON.stringify(title));
    assert.ok(
      title.canvas.some((c) => c.w > 0 && c.h > 0),
      `${label} title canvas has a size`
    );
    assert.ok(title.activePlugins > 0, `${label} real game plugins are loaded`);
    assert.ok(title.startMapId > 0, `${label} defines a start map`);
    assert.equal(await errorOverlayText(page), "", `${label} no title error overlay`);

    // A real user gesture unlocks audio; real-game title music (including
    // encrypted MZ .ogg_ assets) should load and start playing.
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
        hasBuffer: !!buf,
        playing: !!buf && (typeof buf.isPlaying === "function" ? !!buf.isPlaying() : true),
      };
    });
    console.log("  audio:", JSON.stringify(audio));
    assert.ok(audioReady && audio.bgm && audio.playing, `${label} title BGM loaded and playing after gesture`);

    const started = await page.evaluate(() => {
      try {
        const scene = SceneManager._scene;
        // Some real games (e.g. GALV_CustomTitle) wait on a "Press Start"
        // overlay before the command window becomes usable; dismiss it through
        // the same flag the plugin uses so the engine path can be exercised.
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
    await page.waitForTimeout(1800);

    const map = await page.evaluate(() => {
      const mapId = typeof $gameMap !== "undefined" && $gameMap ? $gameMap.mapId() : 0;
      return {
        scene: SceneManager._scene?.constructor?.name,
        mapId,
        mapName: $dataMapInfos?.[mapId]?.name || "",
        dataTiles: $dataMap?.data?.length || 0,
        party: typeof $gameParty !== "undefined" ? $gameParty.members().map((m) => m.name()) : [],
        hasSpriteset: SceneManager._scene?.children?.some((c) => c?.constructor?.name === "Spriteset_Map") || false,
        canvas: [...document.querySelectorAll("canvas")].map((c) => ({ w: c.width, h: c.height })),
        overlay: ["errorPrinter", "errorName", "errorMessage", "errorTrace"]
          .map((id) => document.getElementById(id)?.textContent?.trim() || "")
          .filter(Boolean)
          .join(" | "),
      };
    });
    console.log("  map:", JSON.stringify({ mapId: map.mapId, mapName: map.mapName, party: map.party, hasSpriteset: map.hasSpriteset }));
    assert.equal(map.scene, "Scene_Map", `${label} reached Scene_Map`);
    assert.equal(map.mapId, title.startMapId, `${label} map id equals startMapId`);
    assert.ok(map.dataTiles > 0, `${label} map data loaded`);
    assert.ok(map.party.length > 0, `${label} new game party initialized`);
    assert.ok(map.hasSpriteset, `${label} map spriteset created`);
    assert.ok(
      map.canvas.some((c) => c.w > 0 && c.h > 0),
      `${label} map canvas has a size`
    );
    assert.equal(map.overlay, "", `${label} no map error overlay`);

    // Exercise the real games' plugin-customized menu / save / load scenes.
    for (const sceneName of ["Scene_Menu", "Scene_Save", "Scene_Load"]) {
      const pushed = await page.evaluate((name) => {
        try {
          const Ctor = window[name];
          if (typeof Ctor !== "function") return `missing ${name}`;
          if (SceneManager._scene?.constructor?.name !== "Scene_Map") SceneManager.goto(Scene_Map);
          SceneManager.push(Ctor);
          return "ok";
        } catch (e) {
          return String((e && e.stack) || e);
        }
      }, sceneName);
      assert.equal(pushed, "ok", `${label} open ${sceneName}: ${pushed}`);
      await page.waitForFunction((name) => SceneManager._scene?.constructor?.name === name, sceneName, { timeout: 10000 });
      await page.waitForTimeout(500);
      const scene = await page.evaluate(() => ({
        scene: SceneManager._scene?.constructor?.name,
        children: SceneManager._scene?.children?.length || 0,
      }));
      assert.equal(scene.scene, sceneName, `${label} ${sceneName} active`);
      assert.ok(scene.children > 0, `${label} ${sceneName} rendered children`);
      assert.equal(await errorOverlayText(page), "", `${label} no error overlay in ${sceneName}`);
      const returned = await page.evaluate(() => {
        try {
          SceneManager.goto(Scene_Map);
          return "ok";
        } catch (e) {
          return String((e && e.stack) || e);
        }
      });
      assert.equal(returned, "ok", `${label} return to map from ${sceneName}`);
      await page.waitForFunction(() => SceneManager._scene?.constructor?.name === "Scene_Map", null, { timeout: 10000 });
      await page.waitForTimeout(300);
    }
    console.log("  menu/save/load scenes OK");

    // Wait for any map-start plugin saves/requests to settle, then save slot 90.
    const saved = await page.evaluate(
      async ({ engine, slot }) => {
        try {
          const ok = engine === "mv" ? DataManager.saveGame(slot) : await DataManager.saveGame(slot);
          if (typeof ConfigManager !== "undefined" && typeof ConfigManager.save === "function") ConfigManager.save();
          return { ok: ok !== false && ok !== undefined, raw: ok };
        } catch (e) {
          return { ok: false, error: String((e && e.stack) || e) };
        }
      },
      { engine: game.engine, slot: SLOT }
    );
    assert.ok(saved.ok, `${label} map save succeeded: ${saved.error || ""}`);
    await page.waitForFunction(
      () => {
        const s = window.__RMO__?.status();
        return s && s.state === "synced" && s.pending === 0;
      },
      null,
      { timeout: 20000 }
    );

    const detail = await (await req.get(`${BASE}/api/v1/games/${game.id}`)).json();
    const entry = (detail.saves || []).find((s) => s.name === saveName && !s.deleted);
    assert.ok(entry, `${label} ${saveName} synced to cloud`);
    assert.equal(entry.kind, "slot", `${label} save kind slot`);
    assert.equal(entry.slot, SLOT, `${label} save slot ${SLOT}`);
    assert.equal(entry.location, map.mapName, `${label} save summary location matches map name`);
    assert.ok(entry.characters?.includes(map.party[0]), `${label} save summary includes party leader`);

    // Transfer to another normal map to exercise real map loading, event setup,
    // prefetch/cache handling and encrypted assets beyond the starting map.
    const targetMap = await page.evaluate(() => {
      const start = $gameMap.mapId();
      for (let i = 1; i < $dataMapInfos.length; i++) {
        const info = $dataMapInfos[i];
        if (!info || !info.name || i === start) continue;
        if (/(end\s*screen|credit|game\s*over|title)/i.test(info.name)) continue;
        return { id: i, name: info.name };
      }
      return null;
    });
    assert.ok(targetMap, `${label} has another normal map to transfer to`);
    const reserved = await page.evaluate(
      ({ id }) => {
        try {
          $gamePlayer.reserveTransfer(id, 1, 1, 2, 0);
          return true;
        } catch (e) {
          return String((e && e.stack) || e);
        }
      },
      { id: targetMap.id }
    );
    assert.equal(reserved, true, `${label} reserve map transfer: ${reserved}`);
    await page.waitForFunction(
      (id) => SceneManager._scene?.constructor?.name === "Scene_Map" && typeof $gameMap !== "undefined" && $gameMap?._mapId === id,
      targetMap.id,
      { timeout: 15000 }
    );
    await page.waitForTimeout(800);
    const transferred = await page.evaluate(() => {
      const id = $gameMap.mapId();
      return {
        id,
        name: $dataMapInfos?.[id]?.name || "",
        tiles: $dataMap?.data?.length || 0,
        spriteset: SceneManager._scene?.children?.some((c) => c?.constructor?.name === "Spriteset_Map") || false,
      };
    });
    console.log("  transferred map:", JSON.stringify({ from: map.mapName, to: transferred.name }));
    assert.equal(transferred.id, targetMap.id, `${label} transferred to target map`);
    assert.ok(transferred.tiles > 0, `${label} transferred map data loaded`);
    assert.ok(transferred.spriteset, `${label} transferred map spriteset created`);
    assert.equal(await errorOverlayText(page), "", `${label} no error overlay after map transfer`);

    const eventsRes = await req.get(`${BASE}/api/v1/admin/games/${game.id}/events?limit=200`);
    assert.equal(eventsRes.status(), 200, `${label} diagnostics events endpoint`);
    const gameEvents = (await eventsRes.json()).events || [];
    const errors = gameEvents.filter((e) => e.level === "error");
    assert.equal(errors.length, 0, `${label} runtime diagnostics reported no errors: ${JSON.stringify(errors.slice(0, 3))}`);

    assert.deepEqual(events.pageErrors, [], `${label} no page errors during gameplay`);
    assert.deepEqual(events.consoleErrors, [], `${label} no console errors during gameplay`);
    assert.deepEqual(events.requestFailures, [], `${label} no failed asset requests during gameplay`);

    await page.close();
    page = null;

    // Relaunch the game and load the cloud slot through the engine.
    ({ page, events } = await launchGame(req, context, game, `${label} reload`));
    const loaded = await page.evaluate(
      async ({ engine, slot }) => {
        try {
          const ok = engine === "mv" ? DataManager.loadGame(slot) : await DataManager.loadGame(slot);
          const success = engine === "mv" ? ok === true : ok === 0;
          const mapId = typeof $gameMap !== "undefined" && $gameMap ? $gameMap.mapId() : 0;
          return {
            success,
            raw: ok,
            mapId,
            party: typeof $gameParty !== "undefined" ? $gameParty.members().map((m) => m.name()) : [],
          };
        } catch (e) {
          return { success: false, error: String((e && e.stack) || e) };
        }
      },
      { engine: game.engine, slot: SLOT }
    );
    console.log("  reload load:", JSON.stringify(loaded));
    assert.ok(loaded.success, `${label} engine loaded slot ${SLOT}: ${loaded.error || ""}`);
    assert.equal(loaded.mapId, map.mapId, `${label} loaded save restores map id`);
    assert.deepEqual(loaded.party, map.party, `${label} loaded save restores party`);
    assert.equal(await errorOverlayText(page), "", `${label} no error overlay after loading save`);
    assert.deepEqual(events.pageErrors, [], `${label} no page errors after reload`);
    assert.deepEqual(events.consoleErrors, [], `${label} no console errors after reload`);
    assert.deepEqual(events.requestFailures, [], `${label} no failed requests after reload`);
  } finally {
    if (page) await page.close().catch(() => {});
    await deleteSlotSave(req, game.id, saveName).catch((e) => console.log(`  cleanup warning: ${e.message}`));
  }
}

async function main() {
  const browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 820 } });
    const req = context.request;
    await apiLogin(req, { base: BASE, username: USER, password: PASS });
    const games = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
    const mv = games.find((g) => g.engine === "mv");
    const mz = games.find((g) => g.engine === "mz");
    assert.ok(mv && mz, "need one registered real MV and MZ game");
    for (const game of [mv, mz]) await checkGame(req, context, game);
    await context.close();
  } finally {
    await browser.close();
  }
  console.log("\nREAL GAME GAMEPLAY CHECKS PASSED");
}

main().catch((e) => {
  console.error("GAMEPLAY CHECKS FAILED:", e);
  process.exit(1);
});
