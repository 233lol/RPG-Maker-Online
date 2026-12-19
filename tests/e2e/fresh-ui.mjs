// Fresh-instance UI flow: first-run setup → scan/register a game → library → create user.
import { chromium } from "playwright-core";
import fs from "node:fs";
import assert from "node:assert/strict";

const BASE = process.env.RMO_BASE || "http://localhost:8090";
const GAME_PATH = process.env.RMO_GAME_PATH || "C:\\Users\\fjf\\Desktop\\game\\CallGate";
const executablePath =
  process.env.RMO_BROWSER ||
  ["C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Google/Chrome/Application/chrome.exe"].find((p) => fs.existsSync(p));
const browser = await chromium.launch({ executablePath, headless: process.env.RMO_HEADLESS !== "0" });
const page = await (await browser.newContext({ viewport: { width: 1360, height: 900 } })).newPage();
page.on("pageerror", (e) => console.log("[pageerror]", e.message));
page.on("dialog", (d) => d.accept().catch(() => {}));

// 1. first-run setup
await page.goto(BASE + "/", { waitUntil: "networkidle" });
await page.waitForURL("**/setup");
await page.getByPlaceholder("3-32 位字母、数字、下划线、横线或点").fill("admin");
await page.getByPlaceholder("至少 8 位").fill("admin12345");
await page.getByPlaceholder("再次输入密码").fill("admin12345");
await page.getByRole("button", { name: "创建并进入游戏库" }).click();
await page.waitForURL("**/library", { timeout: 15000 });
await page.waitForSelector(".empty-box");
console.log("setup OK; empty library shown");

// 2. scan + register via UI
await page.getByRole("link", { name: "游戏管理", exact: true }).click();
await page.waitForSelector(".scan-panel");
await page.locator(".scan-row input").fill(GAME_PATH);
await page.getByRole("button", { name: "扫描目录" }).click();
await page.waitForSelector(".cand-name", { timeout: 15000 });
const cand = await page.locator(".cand-name").first().innerText();
assert.ok((await page.locator(".cand-name").count()) >= 1, "candidate found");
await page.getByRole("button", { name: /登记所选/ }).click();
await page.waitForSelector(".result-note", { timeout: 15000 });
const note = await page.locator(".result-note").innerText();
console.log("scan candidate:", cand, "| result:", note.trim());
assert.ok(note.includes("成功登记 1 个"), "one game registered");
await page.waitForFunction(() => document.querySelectorAll(".games-panel .el-table__row").length >= 1, null, { timeout: 10000 });

// 3. library shows the game
await page.getByRole("link", { name: "游戏库", exact: true }).click();
await page.waitForSelector(".game-card .card-body h3", { timeout: 10000 });
console.log("library card:", await page.locator(".game-card .card-body h3").first().innerText());

// 4. create a second user via UI
await page.getByRole("link", { name: "用户管理", exact: true }).click();
await page.waitForSelector(".users-panel .el-table__row");
await page.getByRole("button", { name: "新建用户" }).click();
await page.locator(".el-dialog").getByPlaceholder("3-32 位字母、数字、下划线、横线或点").fill("player1");
await page.locator(".el-dialog").getByPlaceholder("至少 8 位").fill("playerpass1");
await page.getByRole("button", { name: "创建用户" }).click();
await page.waitForFunction(() => [...document.querySelectorAll(".user-name")].some((e) => e.textContent.includes("player1")), null, { timeout: 10000 });
console.log("user creation OK; users:", await page.locator(".users-panel .el-table__row").count());

await browser.close();
console.log("FRESH UI FLOW PASSED");
