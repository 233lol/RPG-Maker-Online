// Verifies that the bundled Cheat UI (embedded from third_party/cheat-ui) is
// loaded on demand, opens with Ctrl+C, and does not write anything into the
// original game folders.
import fs from "node:fs";
import path from "node:path";
import assert from "node:assert/strict";
import { baseUrl, launchBrowser, apiLogin, SHOTS, testGamesDir } from "./common.mjs";

const BASE = baseUrl("http://localhost:8090");
const MV_ROOT = process.env.RMO_MV_ROOT || path.join(testGamesDir(), "gamedev-the-beginning");
const MZ_ROOT = process.env.RMO_MZ_ROOT || path.join(testGamesDir(), "hitori");
const MV_WEB_ROOT = fs.existsSync(path.join(MV_ROOT, "www", "index.html")) ? path.join(MV_ROOT, "www") : MV_ROOT;

async function main() {
  const mvCheatBefore = fs.existsSync(path.join(MV_WEB_ROOT, "cheat"));
  const mzCheatBefore = fs.existsSync(path.join(MZ_ROOT, "cheat"));
  const browser = await launchBrowser({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({ viewport: { width: 1366, height: 820 } });
  const req = context.request;
  await apiLogin(req, { base: BASE });
  const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
  const mv = games.find((g) => g.engine === "mv");
  const mz = games.find((g) => g.engine === "mz");
  assert.ok(mv && mz, "need MV and MZ games");

  for (const game of [mv, mz]) {
    console.log(`\n[cheat ${game.engine}] ${game.name}`);
    const launch = await req.post(`${BASE}/launch/${game.id}`, { maxRedirects: 0 });
    assert.equal(launch.status(), 303);
    const loc = new URL(launch.headers()["location"]);
    const page = await context.newPage();
    const errors = [];
    const cheatResponses = [];
    page.on("dialog", (d) => d.accept().catch(() => {}));
    page.on("pageerror", (e) => errors.push("pageerror: " + e.message));
    page.on("console", (m) => {
      if (m.type() === "error") errors.push("console: " + m.text());
    });
    page.on("response", (r) => {
      if (r.url().includes("/cheat/")) cheatResponses.push(`${r.status()} ${new URL(r.url()).pathname}`);
    });
    await page.goto(loc.href, { waitUntil: "domcontentloaded" });
    await page.waitForFunction(() => !!window.__RMO__, null, { timeout: 20000 });
    await page.waitForFunction(
      () => {
        return typeof SceneManager !== "undefined" && SceneManager._scene && typeof Input !== "undefined" && Input._currentState;
      },
      null,
      { timeout: 30000 }
    );
    const lazy = await page.evaluate(() => ({
      applied: window.__CHEAT_APPLIED__ === true,
      hasApp: !!document.getElementById("app"),
      links: document.querySelectorAll('link[href*="cheat/"]').length,
      scripts: [...document.scripts].filter((s) => (s.getAttribute("src") || "").includes("cheat/")).length,
    }));
    console.log("  before trigger:", JSON.stringify(lazy));
    assert.equal(lazy.applied, false, "cheat bundle stays unloaded until requested");
    assert.equal(lazy.hasApp, false, "#app not created before cheat UI is requested");
    assert.equal(lazy.links, 0, "no cheat stylesheets injected before request");
    assert.equal(lazy.scripts, 0, "no cheat script tags injected before request");

    // Ctrl+C loads the on-demand cheat UI and opens it via a real keyboard event.
    await page.keyboard.press("Control+c");
    await page.waitForFunction(
      () => window.__CHEAT_APPLIED__ === true && !!document.querySelector('link[href*="cheat/css/main.css"]'),
      null,
      { timeout: 20000 }
    );
    // The injected loader sets __CHEAT_APPLIED__ before its async Vue bundle
    // mounts #app. Wait for the mounted application (and its controller)
    // instead of a fixed delay so slow real-game boot sequences do not race.
    await page.waitForFunction(() => !!document.querySelector("#app .v-application"), null, { timeout: 20000 });
    await page
      .waitForFunction(() => !!document.querySelector("#cheat-modal, .cheat-window, .v-overlay--active"), null, { timeout: 10000 })
      .catch(() => {});
    await page.waitForTimeout(400);

    const state = await page.evaluate(() => {
      const app = document.getElementById("app");
      const links = [...document.querySelectorAll("link")].map((l) => l.getAttribute("href")).filter((h) => h && h.includes("cheat/"));
      const scripts = [...document.scripts].map((s) => s.getAttribute("src")).filter((s) => s && s.includes("cheat/"));
      const root = document.querySelector(".v-application");
      return {
        applied: window.__CHEAT_APPLIED__ === true,
        app: app
          ? {
              children: app.children.length,
              display: getComputedStyle(app).display,
              visibility: getComputedStyle(app).visibility,
              opacity: getComputedStyle(app).opacity,
              rect: [Math.round(app.getBoundingClientRect().width), Math.round(app.getBoundingClientRect().height)],
            }
          : null,
        vApp: root
          ? {
              display: getComputedStyle(root).display,
              visibility: getComputedStyle(root).visibility,
              text: (root.innerText || "").slice(0, 300),
            }
          : null,
        links,
        scripts,
        rmo: !!window.__RMO__,
        sync: window.__RMO__?.status(),
        scene: SceneManager._scene?.constructor?.name,
        gameTitle: window.__RMO__?.boot?.game?.name,
      };
    });
    console.log(
      "  loaded:",
      JSON.stringify({
        applied: state.applied,
        app: state.app,
        links: state.links.length,
        scripts: state.scripts,
        scene: state.scene,
        sync: state.sync.state,
      })
    );
    assert.equal(state.applied, true, "cheat import.js executed");
    assert.ok(state.app, "#app container created by cheat plugin");
    assert.ok(state.links.length >= 4, "cheat stylesheets injected");
    assert.ok(
      state.scripts.some((s) => s.includes("cheat/init/setup.js")),
      "cheat setup.js module requested"
    );
    assert.equal(state.rmo, true, "RMO runtime still active");

    const hitOpen = await page.evaluate(() => {
      const el = document.elementFromPoint(innerWidth / 2, innerHeight / 2);
      const app = document.getElementById("app");
      return { inCheatApp: !!el?.closest("#app"), idle: app?.getAttribute("data-rmo-cheat-idle") || "", tag: el?.tagName || "" };
    });
    console.log("  pointer target while open:", JSON.stringify(hitOpen));
    assert.equal(hitOpen.inCheatApp, true, "open cheat UI should receive pointer events");
    assert.equal(hitOpen.idle, "", "idle marker removed while cheat UI is open");
    const opened = await page.evaluate(() => {
      const root = document.querySelector(".v-application");
      const visibleText = (document.body.innerText || "").replace(/\s+/g, " ").trim();
      const overlay = [...document.querySelectorAll(".v-overlay, .v-navigation-drawer, .v-card, .v-window")].filter((e) => {
        const r = e.getBoundingClientRect();
        return r.width > 50 && r.height > 50 && getComputedStyle(e).visibility !== "hidden";
      }).length;
      return {
        vApp: root ? { display: getComputedStyle(root).display, visibility: getComputedStyle(root).visibility } : null,
        overlayCount: overlay,
        textSample: visibleText.slice(0, 400),
        activeEl: document.activeElement?.tagName,
        // Match all shipped cheat-ui locales; English titles are uppercased by CSS.
        hasCheatText: /作弊|修改|cheat|角色|数据库|全局变量|チート|치트/i.test(visibleText),
      };
    });
    console.log(
      "  after Ctrl+C:",
      JSON.stringify({
        overlayCount: opened.overlayCount,
        vApp: opened.vApp,
        hasCheatText: opened.hasCheatText,
        text: opened.textSample.slice(0, 160),
      })
    );
    assert.ok(opened.hasCheatText && opened.overlayCount > 0, "cheat UI should be visible after Ctrl+C");
    await page.screenshot({ path: path.join(SHOTS, `rmo-cheat-${game.engine}.png`) });

    // Second Ctrl+C closes it again.
    await page.keyboard.press("Control+c");
    await page.waitForTimeout(500);
    const closedText = await page.evaluate(() => {
      const visibleText = (document.body.innerText || "").replace(/\s+/g, " ").trim();
      return visibleText.slice(0, 200);
    });
    console.log("  after second Ctrl+C, visible text:", JSON.stringify(closedText.slice(0, 80)));
    await page.waitForFunction(() => document.getElementById("app")?.getAttribute("data-rmo-cheat-idle") === "1", null, { timeout: 5000 });
    // While the cheat window is closed its full-screen #app layer must not
    // swallow clicks / touches meant for the game canvas or touch gamepad.
    const hitClosed = await page.evaluate(() => {
      const el = document.elementFromPoint(innerWidth / 2, innerHeight / 2);
      const app = document.getElementById("app");
      return { inCheatApp: !!el?.closest("#app"), tag: el?.tagName || "", idle: app?.getAttribute("data-rmo-cheat-idle") || "" };
    });
    console.log("  pointer target while closed:", JSON.stringify(hitClosed));
    assert.equal(hitClosed.inCheatApp, false, "closed cheat UI must not block pointer events to the game");
    assert.equal(hitClosed.idle, "1", "idle cheat layer marked pointer-events:none");
    const hitClosedAgain = await page.evaluate(() => !!document.elementFromPoint(innerWidth / 2, innerHeight / 2)?.closest("#app"));
    assert.equal(hitClosedAgain, false, "pointer events return to the game after closing cheat UI");

    // Embedded assets are served on the game origin with the runtime cookie.
    const origin = loc.origin;
    for (const [p, marker] of [
      ["/cheat/init/import.js", "applyCheat"],
      ["/cheat/version.js", "RPGVERSION"],
      ["/cheat/init/setup.js", "cheat"],
      ["/cheat/standalone.html", "/_rmo/runtime.js"],
    ]) {
      const r = await req.get(origin + p);
      const body = await r.text();
      assert.equal(r.status(), 200, `${p} status`);
      assert.ok(body.includes(marker), `${p} marker ${marker}`);
    }
    console.log(
      "  embedded assets served:",
      [...new Set(cheatResponses)].filter((r) => !r.startsWith("200")).length === 0
        ? "all requests 200"
        : [...new Set(cheatResponses)].join(", ")
    );
    assert.ok(
      cheatResponses.some((r) => r === "200 /cheat/init/import.js"),
      "browser loaded embedded import.js"
    );
    assert.ok(
      cheatResponses.some((r) => r === "200 /cheat/init/setup.js"),
      "browser loaded embedded setup.js"
    );
    if (errors.length) console.log("  page errors:", [...new Set(errors)].slice(0, 5));
    await page.close();
  }

  // Original game folders must not have been modified by runtime injection/cheat.
  assert.equal(fs.existsSync(path.join(MV_WEB_ROOT, "cheat")), mvCheatBefore, "MV original folder must not gain a cheat directory");
  assert.equal(fs.existsSync(path.join(MZ_ROOT, "cheat")), mzCheatBefore, "MZ original folder must not gain a cheat directory");
  console.log("\noriginal game directories untouched");

  await context.close();
  await browser.close();
  console.log("\nCHEAT UI CHECKS PASSED");
}

main().catch((e) => {
  console.error("CHEAT UI CHECKS FAILED:", e);
  process.exit(1);
});
