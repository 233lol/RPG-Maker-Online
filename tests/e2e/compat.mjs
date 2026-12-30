// Real-game per-game runtime config regression: verifies admin compat switches
// propagate into real game origins — disable_cheat suppresses the embedded
// cheat UI entirely, and disable_saves shows the runtime banner and makes the
// server reject engine saves.
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, USER, PASS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8080");
const IGNORED_CONSOLE_ERRORS = [/Permissions policy violation: unload is not allowed/i];

function watchPage(page) {
  const state = { consoleErrors: [], pageErrors: [], cheatResponses: [] };
  page.on("dialog", (d) => d.accept().catch(() => {}));
  page.on("console", (m) => {
    if (m.type() === "error" && !IGNORED_CONSOLE_ERRORS.some((re) => re.test(m.text()))) state.consoleErrors.push(m.text());
  });
  page.on("pageerror", (e) => state.pageErrors.push(e.message));
  page.on("response", (r) => {
    if (r.url().includes("/cheat/")) state.cheatResponses.push(`${r.status()} ${new URL(r.url()).pathname}`);
  });
  return state;
}

async function launchGame(req, context, game) {
  const launch = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
  assert.equal(launch.status(), 303, `${game.engine} launch status`);
  const location = launch.headers()["location"];
  assert.ok(location, `${game.engine} launch location`);
  const page = await context.newPage();
  const events = watchPage(page);
  await page.goto(new URL(location, BASE).href, { waitUntil: "domcontentloaded" });
  await page.waitForFunction(
    (engine) => {
      if (!window.__RMO__ || typeof SceneManager === "undefined" || typeof DataManager === "undefined") return false;
      if (typeof $dataSystem === "undefined" || !$dataSystem) return false;
      if (typeof Input === "undefined" || !Input._currentState || typeof StorageManager === "undefined") return false;
      if (engine === "mv" ? typeof StorageManager.save !== "function" : typeof StorageManager.saveObject !== "function") return false;
      return SceneManager._scene?.constructor?.name === "Scene_Title";
    },
    game.engine,
    { timeout: 40000 }
  );
  await page.waitForTimeout(600);
  return { page, events };
}

async function patchCompat(req, game, body) {
  const res = await req.patch(`${BASE}/api/v1/admin/games/${game.id}/compat`, {
    data: body,
    headers: { Origin: BASE },
  });
  assert.equal(res.status(), 200, `${game.engine} compat PATCH ${JSON.stringify(body)}: ${await res.text()}`);
  return res.json();
}

async function getCompat(req, game) {
  const res = await req.get(`${BASE}/api/v1/admin/games/${game.id}/compat`);
  assert.equal(res.status(), 200, `${game.engine} compat GET`);
  return res.json();
}

async function main() {
  const browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({ viewport: { width: 1280, height: 820 } });
  const req = context.request;
  await apiLogin(req, { base: BASE, username: USER, password: PASS });
  const games = (await (await req.get(`${BASE}/api/v1/games`)).json()).games || [];
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "need one registered real MV and MZ game");

  let mvPage = null;
  let mzPage = null;
  try {
    // ---------- 1. disable_cheat on MV ----------
    console.log(`\n[compat mv] disable_cheat ${mv.name}`);
    const patchedCheat = await patchCompat(req, mv, { disable_cheat: true });
    assert.equal(patchedCheat.runtime_config.disable_cheat, true, "compat PATCH returns disable_cheat");
    const compatCheat = await getCompat(req, mv);
    assert.equal(compatCheat.runtime_config.disable_cheat, true, "compat GET reports disable_cheat");
    assert.equal(compatCheat.has_embedded_cheat, true, "embedded cheat UI remains available globally");

    const cheatRun = await launchGame(req, context, mv);
    mvPage = cheatRun.page;
    const noCheat = await mvPage.evaluate(async () => {
      await new Promise((r) => setTimeout(r, 1500));
      return {
        bootCheat: window.__RMO__?.boot?.cheat === true,
        applied: window.__CHEAT_APPLIED__ === true,
        hasApp: !!document.getElementById("app"),
        links: document.querySelectorAll('link[href*="cheat/"]').length,
        scripts: [...document.scripts].filter((s) => (s.getAttribute("src") || "").includes("cheat/")).length,
        scene: SceneManager._scene?.constructor?.name,
        canvas: [...document.querySelectorAll("canvas")].filter((c) => c.width > 0 && c.height > 0).length,
        errorText: ["errorPrinter", "errorName", "errorMessage", "errorTrace"]
          .map((id) => document.getElementById(id)?.textContent?.trim() || "")
          .filter(Boolean)
          .join(" | "),
      };
    });
    console.log("  runtime:", JSON.stringify(noCheat));
    assert.equal(noCheat.bootCheat, false, "boot payload has cheat disabled");
    assert.equal(noCheat.applied, false, "cheat plugin not applied");
    assert.equal(noCheat.hasApp, false, "#app layer not created");
    assert.equal(noCheat.links, 0, "no cheat stylesheet links");
    assert.equal(noCheat.scripts, 0, "no cheat script tags");
    assert.equal(noCheat.scene, "Scene_Title", "game still loads title");
    assert.ok(noCheat.canvas > 0, "game canvas present");
    assert.equal(noCheat.errorText, "", "no game error overlay");
    assert.deepEqual(cheatRun.events.cheatResponses, [], "no cheat asset requests made");
    assert.deepEqual(cheatRun.events.pageErrors, [], "no page errors with cheat disabled");
    assert.deepEqual(cheatRun.events.consoleErrors, [], "no console errors with cheat disabled");
    await mvPage.close();
    mvPage = null;

    await patchCompat(req, mv, { disable_cheat: false });
    assert.equal((await getCompat(req, mv)).runtime_config.disable_cheat, false, "disable_cheat restored");

    // ---------- 2. disable_saves on MZ ----------
    console.log(`\n[compat mz] disable_saves ${mz.name}`);
    const patchedSaves = await patchCompat(req, mz, { disable_saves: true });
    assert.equal(patchedSaves.runtime_config.disable_saves, true, "compat PATCH returns disable_saves");
    assert.equal((await getCompat(req, mz)).runtime_config.disable_saves, true, "compat GET reports disable_saves");

    const savesRun = await launchGame(req, context, mz);
    mzPage = savesRun.page;
    const before = await mzPage.evaluate(() => ({
      bootDisabled: window.__RMO__?.boot?.savesDisabled === true,
      banner: document.getElementById("rmo-saves-disabled-banner")?.textContent?.trim() || "",
    }));
    assert.equal(before.bootDisabled, true, "boot payload has saves disabled");
    assert.ok(before.banner.length > 0, "saves-disabled banner shown");
    console.log("  banner:", JSON.stringify(before.banner));

    const saveAttempt = await mzPage.evaluate(async () => {
      try {
        await DataManager.saveGame(91);
        return { ok: true };
      } catch (e) {
        return { ok: false, error: String((e && e.stack) || e) };
      }
    });
    assert.equal(saveAttempt.ok, true, `engine save call completed: ${saveAttempt.error || ""}`);
    await mzPage.waitForFunction(
      () => {
        const s = window.__RMO__?.status();
        return s && s.state === "error" && !!s.message;
      },
      null,
      { timeout: 15000 }
    );
    const status = await mzPage.evaluate(() => window.__RMO__.status());
    console.log("  sync reaction:", JSON.stringify({ state: status.state, message: status.message }));
    assert.equal(status.state, "error", "sync reports rejected save");
    assert.ok(status.message.length > 0, "sync error message present");

    const detail = await (await req.get(`${BASE}/api/v1/games/${mz.id}`)).json();
    assert.ok(!(detail.saves || []).some((s) => s.name === "file91.rmmzsave" && !s.deleted), "disabled save was not stored on server");
    assert.deepEqual(savesRun.events.pageErrors, [], "no page errors with saves disabled");
    const unexpectedConsoleErrors = savesRun.events.consoleErrors.filter((text) => !/status of 403/i.test(text));
    assert.deepEqual(unexpectedConsoleErrors, [], "no unexpected console errors with saves disabled");
    await mzPage.close();
    mzPage = null;

    await patchCompat(req, mz, { disable_saves: false });
    assert.notEqual((await getCompat(req, mz)).runtime_config.disable_saves, true, "disable_saves restored");
  } finally {
    if (mvPage) await mvPage.close().catch(() => {});
    if (mzPage) await mzPage.close().catch(() => {});
    await patchCompat(req, mv, { disable_cheat: false }).catch(() => {});
    await patchCompat(req, mz, { disable_saves: false }).catch(() => {});
    await context.close();
    await browser.close();
  }
  console.log("\nREAL GAME RUNTIME CONFIG CHECKS PASSED");
}

main().catch((e) => {
  console.error("RUNTIME CONFIG CHECKS FAILED:", e);
  process.exit(1);
});
