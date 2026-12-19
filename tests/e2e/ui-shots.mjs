// Captures screenshots of manager pages for visual inspection during development.
import { chromium } from "playwright-core";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const BASE = process.env.RMO_BASE || "http://localhost:8080";
const OUT = process.env.RMO_SHOTS || os.tmpdir();
const executablePath =
  process.env.RMO_BROWSER ||
  ["C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Google/Chrome/Application/chrome.exe"].find((p) => fs.existsSync(p));
const browser = await chromium.launch({ executablePath, headless: true });
const context = await browser.newContext({ viewport: { width: 1360, height: 900 }, deviceScaleFactor: 1 });
const page = await context.newPage();
page.on("pageerror", (e) => console.log("[pageerror]", e.message));
page.on("console", (m) => { if (m.type() === "error") console.log("[console.error]", m.text()); });
await page.goto(BASE + "/login", { waitUntil: "networkidle" });
await page.getByPlaceholder("用户名").fill("admin");
await page.getByPlaceholder("密码").fill("admin12345");
await page.getByRole("button", { name: "登录", exact: true }).click();
await page.waitForURL("**/library");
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
