// Regression: save snapshots (create/download/restore/delete), per-user storage
// quota controls, and self-service password change UI. Defaults to a server on
// :8090 with admin/admin12345 and at least one MV game. Use a dedicated test DB:
// restoring the test snapshot rewrites files created after the snapshot.
import { chromium } from "playwright-core";
import fs from "node:fs";
import os from "node:os";
import assert from "node:assert/strict";

const BASE = process.env.RMO_BASE || "http://localhost:8090";
const SHOTS = process.env.RMO_SHOTS || os.tmpdir();
const executablePath =
  process.env.RMO_BROWSER ||
  ["C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Google/Chrome/Application/chrome.exe"].find((p) => fs.existsSync(p));
const RID = Math.floor(100 + Math.random() * 800);

async function main() {
  if (!executablePath) throw new Error("No Chromium-based browser found; set RMO_BROWSER");
  const browser = await chromium.launch({ executablePath, headless: process.env.RMO_HEADLESS !== "0" });
  const context = await browser.newContext({ viewport: { width: 1360, height: 900 } });
  const req = context.request;
  assert.equal((await req.post(BASE + "/api/v1/login", { data: { username: "admin", password: "admin12345" } })).status(), 200);
  const games = (await (await req.get(BASE + "/api/v1/games")).json()).games;
  const mv = games.find((g) => g.engine === "mv");
  assert.ok(mv, "need an MV game");

  const snapFile = `file${RID}.rpgsave`;
  const extraFile = `extra${RID}.rpgsave`;
  const upload = async (name, text) => {
    const res = await req.post(`${BASE}/api/v1/games/${mv.id}/saves`, {
      multipart: { files: { name, mimeType: "application/octet-stream", buffer: Buffer.from(text) } },
    });
    assert.equal(res.status(), 200, `import ${name}: ${await res.text()}`);
  };
  const saves = async () => (await (await req.get(`${BASE}/api/v1/games/${mv.id}/saves`)).json()).saves || [];
  const snapshots = async () => (await (await req.get(`${BASE}/api/v1/games/${mv.id}/snapshots`)).json()).snapshots || [];

  // ---------- 1. snapshot create -> mutate -> restore -> delete via UI ----------
  console.log("[1] save snapshots UI");
  await upload(snapFile, "snapshot-one");
  const page = await context.newPage();
  page.on("dialog", (d) => d.accept().catch(() => {}));
  page.on("pageerror", (e) => console.log("[pageerror]", e.message));
  await page.goto(`${BASE}/games/${mv.id}`, { waitUntil: "networkidle" });
  await page.waitForSelector(".snapshots-panel");
  assert.ok(await page.getByRole("heading", { name: "存档快照" }).isVisible(), "snapshot section visible");
  await page.screenshot({ path: `${SHOTS}/rmo-snapshot-before.png` });

  await page.getByRole("button", { name: "创建快照" }).click();
  const createDlg = page.locator(".el-dialog").filter({ hasText: "创建存档快照" });
  await createDlg.waitFor({ state: "visible" });
  await createDlg.locator("input").first().fill(`E2E 快照 ${RID}`);
  await createDlg.locator("textarea").fill("回滚测试备注");
  await createDlg.getByRole("button", { name: "创建快照" }).click();
  const snapName = `E2E 快照 ${RID}`;
  await page.locator(".snapshots-panel").getByText(snapName, { exact: true }).waitFor({ timeout: 10000 });
  let list = await snapshots();
  const snap = list.find((s) => s.name === snapName);
  assert.ok(snap, "snapshot listed by API");
  assert.ok(snap.file_count >= 1 && snap.total_size >= 12, "snapshot has files/size");
  assert.ok(await page.locator(".snapshots-panel").getByText("回滚测试备注").isVisible(), "note visible");
  await page.screenshot({ path: `${SHOTS}/rmo-snapshot-created.png` });

  // Snapshot download is a zip.
  const dl = await req.get(`${BASE}/api/v1/games/${mv.id}/snapshots/${snap.id}/download`);
  assert.equal(dl.status(), 200);
  assert.ok((await dl.body()).subarray(0, 2).equals(Buffer.from("PK")), "snapshot download is a zip");

  // Mutate: change the captured file and add a new file after the snapshot.
  await upload(snapFile, "snapshot-one-changed");
  await upload(extraFile, "created-after-snapshot");
  let map = Object.fromEntries((await saves()).map((s) => [s.name, s]));
  assert.equal(map[snapFile].deleted, false);
  assert.equal(map[extraFile].deleted, false);

  const row = page.locator(".snapshots-panel tr").filter({ hasText: snapName });
  await row.getByRole("button", { name: "回滚" }).click();
  await page.locator(".el-message-box").getByRole("button", { name: "回滚到此快照" }).click();
  await page.locator(".el-message").filter({ hasText: "已回滚快照" }).waitFor({ timeout: 10000 });
  map = Object.fromEntries((await saves()).map((s) => [s.name, s]));
  assert.equal(map[extraFile].deleted, true, "file created after snapshot removed");
  const restored = await req.get(`${BASE}/api/v1/games/${mv.id}/saves/${map[snapFile].id}/download`);
  assert.equal(await restored.text(), "snapshot-one", "captured file restored to snapshot content");

  // Restore again is idempotent (no changes).
  const again = await req.post(`${BASE}/api/v1/games/${mv.id}/snapshots/${snap.id}/restore`);
  assert.equal(again.status(), 200);
  const againBody = await again.json();
  assert.deepEqual(againBody.restored, []);
  assert.deepEqual(againBody.removed, []);

  // Delete snapshot via UI.
  await row.getByRole("button", { name: "删除" }).click();
  await page.locator(".el-message-box").getByRole("button", { name: "删除" }).click();
  await page.getByText(snapName, { exact: true }).waitFor({ state: "detached", timeout: 10000 });
  list = await snapshots();
  assert.ok(!list.some((s) => s.id === snap.id), "snapshot deleted");

  // ---------- 2. admin users quota UI ----------
  console.log("[2] per-user quota UI");
  const userName = `snapuser${RID}`;
  const created = await req.post(BASE + "/api/v1/admin/users", { data: { username: userName, password: "oldpass123", role: "user" } });
  assert.equal(created.status(), 201, await created.text());
  const createdUser = (await created.json()).user;
  await page.goto(`${BASE}/admin/users`, { waitUntil: "networkidle" });
  await page.waitForSelector(".users-panel");
  const userRow = page.locator(".users-panel tr").filter({ hasText: userName });
  await userRow.waitFor({ state: "visible" });
  assert.ok((await userRow.textContent()).includes("不限"), "default quota shows unlimited");
  await userRow.getByRole("button", { name: "配额" }).click();
  const quotaDlg = page.locator(".el-dialog").filter({ hasText: "存档配额" });
  await quotaDlg.waitFor({ state: "visible" });
  const quotaInput = quotaDlg.locator(".el-input-number input");
  await quotaInput.fill("128");
  await quotaInput.blur();
  await quotaDlg.getByRole("button", { name: "保存配额" }).click();
  await page.locator(".el-message").filter({ hasText: "配额已设为" }).waitFor({ timeout: 10000 });
  await page.waitForTimeout(300);
  const adminUsers = (await (await req.get(BASE + "/api/v1/admin/users")).json()).users;
  const updated = adminUsers.find((u) => u.id === createdUser.id);
  assert.equal(updated.quota_bytes, 128 * 1024 * 1024, "quota stored in bytes");
  assert.ok((await userRow.textContent()).includes("128.0 MB"), "quota column updates");
  await page.screenshot({ path: `${SHOTS}/rmo-admin-quota.png` });

  // ---------- 3. self-service password change UI (for the test user) ----------
  console.log("[3] change password UI");
  const userCtx = await browser.newContext({ viewport: { width: 1280, height: 860 } });
  const loginRes = await userCtx.request.post(BASE + "/api/v1/login", { data: { username: userName, password: "oldpass123" } });
  assert.equal(loginRes.status(), 200);
  const userPage = await userCtx.newPage();
  await userPage.goto(`${BASE}/library`, { waitUntil: "networkidle" });
  await userPage.getByRole("button", { name: "账号菜单" }).click();
  await userPage.getByRole("menuitem", { name: "修改密码" }).click();
  const pwDlg = userPage.locator(".el-dialog").filter({ hasText: "修改密码" });
  await pwDlg.waitFor({ state: "visible" });
  const pwInputs = pwDlg.locator("input[type='password']");
  await pwInputs.nth(0).fill("oldpass123");
  await pwInputs.nth(1).fill("newpass123");
  await pwInputs.nth(2).fill("newpass123");
  await pwDlg.getByRole("button", { name: "保存新密码" }).click();
  await userPage.locator(".el-message").filter({ hasText: "密码已修改" }).waitFor({ timeout: 10000 });
  // Current session stays valid; old password rejected; new password works.
  assert.equal((await userCtx.request.get(BASE + "/api/v1/me")).status(), 200);
  const oldLogin = await req.post(BASE + "/api/v1/login", { data: { username: userName, password: "oldpass123" } });
  assert.equal(oldLogin.status(), 401, "old password rejected");
  const newLogin = await req.post(BASE + "/api/v1/login", { data: { username: userName, password: "newpass123" } });
  assert.equal(newLogin.status(), 200, "new password accepted");

  // Cleanup test user.
  await newLogin.dispose();
  await userCtx.close();
  await req.delete(`${BASE}/api/v1/admin/users/${createdUser.id}`);
  await browser.close();
  console.log("\nSNAPSHOT + QUOTA + PASSWORD E2E CHECKS PASSED");
}

main().catch((err) => {
  console.error("NEW FEATURES E2E FAILED:", err);
  process.exit(1);
});
