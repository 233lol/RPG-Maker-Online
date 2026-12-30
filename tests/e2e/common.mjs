// Shared Playwright helpers for the local manager E2E scripts.
import { chromium } from "playwright-core";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";

export const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");

export function testGamesDir() {
  return path.resolve(process.env.RMO_TEST_GAMES_DIR || path.join(REPO_ROOT, "test-games"));
}

export const USER = process.env.RMO_USER || "admin";
export const PASS = process.env.RMO_PASS || "admin12345";
export const HEADLESS = process.env.RMO_HEADLESS !== "0";
export const SHOTS = process.env.RMO_SHOTS || os.tmpdir();

export function baseUrl(fallback = "http://localhost:8080") {
  return process.env.RMO_BASE || fallback;
}

export const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const BROWSER_CANDIDATES = [
  "/usr/bin/google-chrome",
  "/usr/bin/google-chrome-stable",
  "/usr/bin/chromium",
  "/usr/bin/chromium-browser",
  "/snap/bin/chromium",
  "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
  "C:/Program Files/Microsoft/Edge/Application/msedge.exe",
  "C:/Program Files/Google/Chrome/Application/chrome.exe",
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
];

export function findBrowserExecutable() {
  if (process.env.RMO_BROWSER && fs.existsSync(process.env.RMO_BROWSER)) return process.env.RMO_BROWSER;
  return BROWSER_CANDIDATES.find((p) => fs.existsSync(p));
}

export async function launchBrowser(options = {}) {
  const executablePath = findBrowserExecutable();
  if (!executablePath) throw new Error("No Chromium-based browser found; set RMO_BROWSER");
  return chromium.launch({ executablePath, headless: HEADLESS, ...options });
}

export async function apiLogin(request, { base = baseUrl(), username = USER, password = PASS } = {}) {
  const res = await request.post(base + "/api/v1/login", { data: { username, password } });
  assert.equal(res.status(), 200, `api login failed: ${await res.text()}`);
  return res;
}

// Signs in through the manager UI. Works with both Chinese and English UI copy
// (Playwright contexts default to different browser languages).
export async function loginManager(page, { base = baseUrl(), username = USER, password = PASS } = {}) {
  await page.goto(base + "/login", { waitUntil: "domcontentloaded" });
  await page.getByPlaceholder(/用户名|Username/).fill(username);
  await page.getByPlaceholder(/密码|Password/).fill(password);
  await page.getByRole("button", { name: /^(登录|Sign in)$/, exact: true }).click();
  await page.waitForURL("**/library", { timeout: 15000 });
}

export function screenshotPath(name) {
  return path.join(SHOTS, name);
}
