// End-to-end regression against real local MV/MZ games.
// Usage: node smoke.mjs (expects a running server with admin/admin12345 and games 1=MV, 2=MZ)
import { chromium } from "playwright-core";
import fs from "node:fs";
import path from "node:path";
import os from "node:os";

const BASE = process.env.RMO_BASE || "http://localhost:8080";
const GAMES = (process.env.RMO_GAMES || "1,2").split(",").map((x) => Number(x.trim()));
const USER = process.env.RMO_USER || "admin";
const PASS = process.env.RMO_PASS || "admin12345";
const HEADLESS = process.env.RMO_HEADLESS !== "0";
const executablePath =
  process.env.RMO_BROWSER ||
  ["C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Google/Chrome/Application/chrome.exe"].find((p) => fs.existsSync(p));

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function main() {
  if (!executablePath) throw new Error("No Chromium-based browser found; set RMO_BROWSER");
  const browser = await chromium.launch({ executablePath, headless: HEADLESS, args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({ viewport: { width: 1280, height: 820 } });
  const page = await context.newPage();
  const logs = [];
  page.on("console", (m) => {
    if (m.type() === "error" || m.type() === "warning") logs.push(`[console.${m.type()}] ${m.text()}`);
  });
  page.on("pageerror", (e) => logs.push(`[pageerror] ${e.message}`));

  // 1. Manager login
  await page.goto(BASE + "/login", { waitUntil: "domcontentloaded" });
  await page.getByPlaceholder("用户名").fill(USER);
  await page.getByPlaceholder("密码").fill(PASS);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL("**/library", { timeout: 15000 });
  await page.waitForSelector(".game-card", { timeout: 15000 });
  console.log("manager login + library OK, cards:", await page.locator(".game-card").count());
  await page.screenshot({ path: path.join(os.tmpdir(), "rmo-library.png"), fullPage: true });

  for (const gameId of GAMES) {
    console.log(`\n=== game ${gameId} ===`);
    const detail = await page.evaluate(async (id) => (await fetch(`/api/v1/games/${id}`, { credentials: "same-origin" })).json(), gameId).catch(() => null);
    const gameName = detail?.game?.name || `#${gameId}`;
    const [gamePage] = await Promise.all([
      context.waitForEvent("page", { timeout: 15000 }),
      page.evaluate((id) => {
        const f = document.createElement("form");
        f.method = "post";
        f.action = `/launch/${id}`;
        f.target = "_blank";
        document.body.appendChild(f);
        f.submit();
      }, gameId),
    ]);
    gamePage.on("console", (m) => {
      if (m.type() === "error" || m.type() === "warning") logs.push(`[game${gameId} console.${m.type()}] ${m.text()}`);
    });
    gamePage.on("pageerror", (e) => logs.push(`[game${gameId} pageerror] ${e.message}`));
    const reqFailures = [];
    gamePage.on("response", (r) => {
      if (r.status() >= 400 && !r.url().includes("favicon")) reqFailures.push(`${r.status()} ${r.url()}`);
    });
    await gamePage.waitForLoadState("domcontentloaded");
    await sleep(5000);
    console.log("game url:", gamePage.url(), "title:", await gamePage.title());
    const state = await gamePage.evaluate(() => {
      const R = window.__RMO__;
      return {
        rmo: !!R,
        status: R ? R.status() : null,
        canvas: Array.from(document.querySelectorAll("canvas")).map((c) => ({ w: c.width, h: c.height, id: c.id, style: c.getAttribute("style") })),
        errorText: document.querySelector("#errorPrinter")?.textContent || document.querySelector("#errorName")?.textContent || "",
        bodyText: document.body.innerText.slice(0, 500),
        scenes: typeof SceneManager !== "undefined" ? SceneManager._scene?.constructor?.name : null,
        scene: typeof SceneManager !== "undefined" ? SceneManager._scene?.constructor?.name : null,
        hasNw: typeof window.nw,
        engine: window.__RMO__?.boot?.game?.engine,
      };
    });
    console.log("state:", JSON.stringify(state));
    if (reqFailures.length) console.log("request failures:", [...new Set(reqFailures)].slice(0, 10));
    await gamePage.screenshot({ path: path.join(os.tmpdir(), `rmo-game-${gameId}.png`) });

    // 2. Simulate in-game saves through the engine's own StorageManager
    if (state.rmo) {
      const saveResult = await gamePage.evaluate(async () => {
        await new Promise((r) => setTimeout(r, 1500));
        const R = window.__RMO__;
        const engine = R.boot.game.engine;
        try {
          if (engine === "mv") {
            const data = { test: "rpgmaker-online-e2e", n: 42, at: Date.now() };
            StorageManager.save(61, JSON.stringify(data));
            DataManager.saveGlobalInfo?.();
            return { ok: true, loaded: StorageManager.load(61) };
          } else {
            const data = { test: "rpgmaker-online-e2e", n: 42, at: Date.now() };
            await StorageManager.saveObject("file61", data);
            return { ok: true, loaded: await StorageManager.loadObject("file61") };
          }
        } catch (e) {
          return { ok: false, error: String(e && (e.stack || e)) };
        }
      });
      console.log("engine save probe:", JSON.stringify(saveResult));
      const flushed = await gamePage.waitForFunction(() => window.__RMO__?.status()?.state === "synced" && window.__RMO__.status().pending === 0, null, { timeout: 15000 }).then(() => true).catch(() => false);
      console.log("flushed:", flushed, "status:", JSON.stringify(await gamePage.evaluate(() => window.__RMO__.status())));
    }
  }
  console.log("\n--- console log tail ---");
  for (const l of logs.slice(-25)) console.log(l);
  await browser.close();
}

main().catch((e) => {
  console.error("SMOKE FAILED:", e);
  process.exit(1);
});
