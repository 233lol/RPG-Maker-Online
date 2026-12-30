// Captures screenshots of manager pages for visual inspection during development.
import path from "node:path";
import { baseUrl, launchBrowser, loginManager, SHOTS } from "./common.mjs";

const BASE = baseUrl("http://localhost:8080");
const OUT = SHOTS;
const browser = await launchBrowser({ headless: true });
const context = await browser.newContext({ viewport: { width: 1360, height: 900 }, deviceScaleFactor: 1, locale: "zh-CN" });
const page = await context.newPage();
page.on("pageerror", (e) => console.log("[pageerror]", e.message));
page.on("console", (m) => {
  if (m.type() === "error") console.log("[console.error]", m.text());
});
await loginManager(page, { base: BASE });
await page.waitForSelector(".game-card");
await page.waitForTimeout(1200);
await page.screenshot({ path: path.join(OUT, "rmo-ui-library.png"), fullPage: true });

const games = await page.evaluate(async () => (await (await fetch("/api/v1/games")).json()).games);
const mv = games.find((g) => g.engine === "mv");
await page.goto(`${BASE}/games/${mv.id}`, { waitUntil: "networkidle" });
await page.waitForSelector(".hero");
await page.waitForTimeout(600);
await page.screenshot({ path: path.join(OUT, "rmo-ui-detail.png"), fullPage: true });
// open history dialog for first save
const histBtn = page.getByRole("button", { name: "历史" }).first();
if (await histBtn.count()) {
  await histBtn.click();
  await page.waitForTimeout(800);
  await page.screenshot({ path: path.join(OUT, "rmo-ui-history.png") });
  await page.keyboard.press("Escape");
}

await page.goto(`${BASE}/admin/games`, { waitUntil: "networkidle" });
await page.waitForSelector(".scan-panel");
await page.waitForTimeout(400);
await page.screenshot({ path: path.join(OUT, "rmo-ui-admin-games.png"), fullPage: true });

await page.goto(`${BASE}/admin/users`, { waitUntil: "networkidle" });
await page.waitForSelector(".users-panel");
await page.waitForTimeout(400);
await page.screenshot({ path: path.join(OUT, "rmo-ui-admin-users.png"), fullPage: true });

await browser.close();
console.log("screenshots saved to", OUT);
