// Regression: reviews (submit/edit/delete + admin moderation), announcements
// (publish/banner/dismiss/edit re-show/disable/delete), admin overview and
// library tag filtering/rating display. Defaults to a server on :8090 with
// admin/admin12345 and at least one registered game. Use a dedicated test DB:
// the script temporarily appends a unique tag to the selected game and restores
// it afterwards; it creates and removes its own test player and announcements.
import { chromium } from "playwright-core";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import assert from "node:assert/strict";

const BASE = process.env.RMO_BASE || "http://localhost:8090";
const SHOTS = process.env.RMO_SHOTS || os.tmpdir();
const ADMIN_USER = process.env.RMO_USER || "admin";
const ADMIN_PASS = process.env.RMO_PASS || "admin12345";
const executablePath =
  process.env.RMO_BROWSER ||
  ["C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Google/Chrome/Application/chrome.exe"].find((p) => fs.existsSync(p));
const RID = Math.floor(100 + Math.random() * 800);

async function main() {
  if (!executablePath) throw new Error("No Chromium-based browser found; set RMO_BROWSER");
  const browser = await chromium.launch({ executablePath, headless: process.env.RMO_HEADLESS !== "0" });
  const adminCtx = await browser.newContext({ viewport: { width: 1360, height: 900 } });
  const adminReq = adminCtx.request;

  let login = await adminReq.post(BASE + "/api/v1/login", { data: { username: ADMIN_USER, password: ADMIN_PASS } });
  assert.equal(login.status(), 200, await login.text());

  const games = (await (await adminReq.get(BASE + "/api/v1/games")).json()).games;
  const game = games.find((g) => g.engine === "mv") || games[0];
  assert.ok(game, "need at least one registered game");
  const originalTags = game.tags || "";
  const tag = `E2E标签${RID}`;
  let res = await adminReq.patch(`${BASE}/api/v1/games/${game.id}`, { data: { tags: `${originalTags} ${tag}`.trim() } });
  assert.equal(res.status(), 200, "set test tag: " + (await res.text()));

  const playerName = `e2euser${RID}`;
  const playerPass = "pass12345";
  res = await adminReq.post(BASE + "/api/v1/admin/users", { data: { username: playerName, password: playerPass, role: "user" } });
  assert.equal(res.status(), 201, "create test player: " + (await res.text()));
  const playerId = (await res.json()).user.id;

  const playerCtx = await browser.newContext({ viewport: { width: 1360, height: 900 } });
  res = await playerCtx.request.post(BASE + "/api/v1/login", { data: { username: playerName, password: playerPass } });
  assert.equal(res.status(), 200, await res.text());

  const adminPage = await adminCtx.newPage();
  const playerPage = await playerCtx.newPage();
  for (const [label, page] of [["admin", adminPage], ["player", playerPage]]) {
    page.on("dialog", (d) => d.accept().catch(() => {}));
    page.on("pageerror", (e) => console.log(`[${label} pageerror]`, e.message));
  }
  const waitMessage = async (page, text) => {
    await page.locator(".el-message").filter({ hasText: text }).last().waitFor({ state: "visible", timeout: 10000 });
  };
  const gameDetail = async () => (await (await adminReq.get(`${BASE}/api/v1/games/${game.id}`)).json());

  try {
    // ---------- 1. player submits and edits a review via UI ----------
    console.log("[1] player review submit / edit");
    await playerPage.goto(`${BASE}/games/${game.id}`, { waitUntil: "networkidle" });
    await playerPage.waitForSelector(".reviews-panel");
    const editor = playerPage.locator(".review-editor");
    const comment1 = `E2E 好评 ${RID}`;
    await editor.locator(".el-rate__item").nth(4).click(); // 5 stars
    await editor.locator("textarea").fill(comment1);
    await editor.getByRole("button", { name: "提交评价" }).click();
    await playerPage.locator(".review-list .review-item").filter({ hasText: comment1 }).waitFor({ timeout: 10000 });
    await waitMessage(playerPage, "评价已提交");
    let detail = await gameDetail();
    assert.equal(detail.rating_count, 1, "rating_count after submit");
    assert.equal(detail.rating_avg, 5, "rating_avg after submit");
    const review1 = detail.reviews.find((r) => r.comment === comment1);
    assert.ok(review1, "submitted review visible via API");
    assert.equal(review1.username, playerName);
    assert.equal(review1.rating, 5);
    await playerPage.screenshot({ path: path.join(SHOTS, "rmo-reviews-submitted.png"), fullPage: true });

    const comment2 = `E2E 修改评价 ${RID}`;
    await editor.locator(".el-rate__item").nth(2).click(); // 3 stars
    await editor.locator("textarea").fill(comment2);
    await editor.getByRole("button", { name: "更新评价" }).click();
    await playerPage.locator(".review-list .review-item").filter({ hasText: comment2 }).waitFor({ timeout: 10000 });
    await waitMessage(playerPage, "评价已更新");
    detail = await gameDetail();
    assert.equal(detail.rating_count, 1, "update must not add a second review");
    assert.equal(detail.rating_avg, 3, "rating_avg after update");
    assert.equal(detail.reviews[0].comment, comment2);

    // ---------- 2. library tag filter + rating on card + sort option ----------
    console.log("[2] library tag filter / rating display / sort");
    await playerPage.goto(`${BASE}/library`, { waitUntil: "networkidle" });
    await playerPage.waitForSelector(".game-card");
    const totalCards = await playerPage.locator(".game-card").count();
    const chip = playerPage.locator(".filter-chip").filter({ hasText: tag });
    assert.ok((await chip.count()) >= 1, "unique tag chip visible in library");
    await chip.click();
    await playerPage.waitForFunction(
      (name) => {
        const cards = [...document.querySelectorAll(".game-card")];
        return cards.length === 1 && cards[0].textContent.includes(name);
      },
      game.name,
      { timeout: 10000 }
    );
    const cardText = await playerPage.locator(".game-card").first().innerText();
    assert.ok(cardText.includes("3.0 (1)"), `rating shown on card: ${cardText}`);
    await playerPage.locator(".sort-select").click();
    const ratingOpt = playerPage.locator(".el-select-dropdown__item").filter({ hasText: "评分最高" });
    await ratingOpt.waitFor({ state: "visible", timeout: 5000 });
    await ratingOpt.click();
    await playerPage.locator(".game-card").first().waitFor();
    await playerPage.locator(".filter-clear").click();
    await playerPage.waitForFunction((n) => document.querySelectorAll(".game-card").length === n, totalCards, { timeout: 10000 });
    await playerPage.screenshot({ path: path.join(SHOTS, "rmo-library-filters.png"), fullPage: true });

    // ---------- 3. admin deletes the player's review ----------
    console.log("[3] admin review moderation");
    await adminPage.goto(`${BASE}/games/${game.id}`, { waitUntil: "networkidle" });
    await adminPage.waitForSelector(".reviews-panel");
    const reviewItem = adminPage.locator(".review-list .review-item").filter({ hasText: comment2 });
    await reviewItem.waitFor({ timeout: 10000 });
    await reviewItem.getByRole("button", { name: "删除评价" }).click();
    await adminPage.locator(".el-message-box").getByRole("button", { name: "删除评价" }).click();
    await adminPage.locator(".reviews-panel .empty-box.small").waitFor({ timeout: 10000 });
    await waitMessage(adminPage, "评价已删除");
    detail = await gameDetail();
    assert.equal(detail.rating_count, 0, "rating_count after admin delete");
    assert.equal(detail.reviews.length, 0, "reviews empty after admin delete");

    // ---------- 4. player submits and deletes their own review ----------
    console.log("[4] player deletes own review");
    await playerPage.goto(`${BASE}/games/${game.id}`, { waitUntil: "networkidle" });
    await playerPage.waitForSelector(".reviews-panel");
    const comment3 = `待删除评价 ${RID}`;
    await playerPage.locator(".review-editor .el-rate__item").nth(3).click(); // 4 stars
    await playerPage.locator(".review-editor textarea").fill(comment3);
    await playerPage.locator(".review-editor").getByRole("button", { name: "提交评价" }).click();
    await playerPage.locator(".review-list .review-item").filter({ hasText: comment3 }).waitFor({ timeout: 10000 });
    await playerPage.locator(".review-editor").getByRole("button", { name: "删除我的评价" }).click();
    await playerPage.locator(".el-message-box").getByRole("button", { name: "删除评价" }).click();
    await playerPage.locator(".reviews-panel .empty-box.small").waitFor({ timeout: 10000 });
    detail = await gameDetail();
    assert.equal(detail.rating_count, 0, "rating_count after own delete");

    // ---------- 5. announcements: publish / banner / dismiss / edit / disable / delete ----------
    console.log("[5] announcements UI flow");
    await adminPage.goto(`${BASE}/admin/announcements`, { waitUntil: "networkidle" });
    await adminPage.waitForSelector(".list-panel");
    const annTitle = `E2E 公告 ${RID}`;
    const annBody = `E2E 公告内容 ${RID}`;
    await adminPage.locator(".page-head").getByRole("button", { name: "发布公告" }).click();
    const dialog = adminPage.locator(".el-dialog");
    await dialog.waitFor({ state: "visible" });
    await dialog.locator("input").first().fill(annTitle);
    await dialog.locator(".el-radio-button").filter({ hasText: "提醒" }).click();
    await dialog.locator("textarea").fill(annBody);
    await dialog.getByRole("button", { name: "发布公告" }).click();
    const annRow = adminPage.locator(".list-panel tr").filter({ hasText: annTitle });
    await annRow.waitFor({ timeout: 10000 });
    let annList = (await (await adminReq.get(BASE + "/api/v1/admin/announcements")).json()).announcements;
    const ann = annList.find((a) => a.title === annTitle);
    assert.ok(ann, "announcement created via UI");
    assert.equal(ann.level, "warning");
    assert.equal(ann.active, true);

    await playerPage.goto(`${BASE}/library`, { waitUntil: "networkidle" });
    await playerPage.waitForSelector(".game-card");
    const banner = playerPage.locator(".announcement-banner").filter({ hasText: annTitle });
    await banner.waitFor({ timeout: 10000 });
    assert.ok((await banner.innerText()).includes(annBody), "banner shows body");
    await playerPage.screenshot({ path: path.join(SHOTS, "rmo-announcement-banner.png"), fullPage: true });

    // Dismiss and confirm it stays hidden after reload.
    await banner.locator(".ann-close").click();
    await playerPage.locator(".announcement-banner").filter({ hasText: annTitle }).waitFor({ state: "detached" });
    await playerPage.reload({ waitUntil: "networkidle" });
    await playerPage.waitForSelector(".game-card");
    assert.equal(await playerPage.locator(".announcement-banner").filter({ hasText: annTitle }).count(), 0, "dismissed banner stays hidden");

    // Admin edits the body; the updated announcement must re-appear even if edited within the same second.
    await annRow.getByRole("button", { name: "编辑" }).click();
    await dialog.waitFor({ state: "visible" });
    const annBody2 = `${annBody} 已更新`;
    await dialog.locator("textarea").fill(annBody2);
    await dialog.getByRole("button", { name: "保存修改" }).click();
    await adminPage.locator(".list-panel tr").filter({ hasText: annBody2 }).waitFor({ timeout: 10000 });
    await waitMessage(adminPage, "公告已更新");
    await playerPage.reload({ waitUntil: "networkidle" });
    const banner2 = playerPage.locator(".announcement-banner").filter({ hasText: annTitle });
    await banner2.waitFor({ timeout: 10000 });
    assert.ok((await banner2.innerText()).includes(annBody2), "edited banner re-appears with new body");

    // Disable -> banner disappears; delete -> row removed.
    await adminPage.locator(".list-panel tr").filter({ hasText: annTitle }).locator(".el-switch").click();
    await waitMessage(adminPage, "公告已停用");
    await playerPage.reload({ waitUntil: "networkidle" });
    await playerPage.waitForSelector(".game-card");
    assert.equal(await playerPage.locator(".announcement-banner").filter({ hasText: annTitle }).count(), 0, "disabled banner hidden");
    await adminPage.locator(".list-panel tr").filter({ hasText: annTitle }).getByRole("button", { name: "删除" }).click();
    await adminPage.locator(".el-message-box").getByRole("button", { name: "删除公告" }).click();
    await adminPage.locator(".list-panel tr").filter({ hasText: annTitle }).waitFor({ state: "detached", timeout: 10000 });
    await waitMessage(adminPage, "公告已删除");

    // ---------- 6. admin overview dashboard ----------
    console.log("[6] admin overview dashboard");
    await adminPage.goto(`${BASE}/admin/overview`, { waitUntil: "networkidle" });
    await adminPage.waitForSelector(".overview-page .stat-grid");
    const overview = await (await adminReq.get(BASE + "/api/v1/admin/overview")).json();
    assert.ok(overview.users >= 2, "overview users");
    assert.ok(overview.games >= 1, "overview games");
    const pageText = await adminPage.locator(".overview-page").innerText();
    for (const want of ["管理概览", "用户总数", "已登记游戏", "全站累计游玩时长", "最近管理操作"]) {
      assert.ok(pageText.includes(want), `overview page should show: ${want}`);
    }
    assert.ok((await adminPage.locator(".stat-card").count()) >= 8, "overview stat cards");
    assert.equal((await adminPage.locator(".stat-card").first().locator(".stat-value").innerText()).trim(), String(overview.users));
    assert.ok(await adminPage.locator(".overview-grid .game-link").first().isVisible(), "top games table rendered");
    await adminPage.screenshot({ path: path.join(SHOTS, "rmo-admin-overview.png"), fullPage: true });
  } finally {
    // Cleanup through the API so the script can be re-run on the same test DB.
    try {
      const detail = await gameDetail().catch(() => null);
      if (detail?.reviews) {
        for (const rev of detail.reviews) {
          if (rev.user_id === playerId) {
            await adminReq.delete(`${BASE}/api/v1/games/${game.id}/reviews/${playerId}`);
          }
        }
      }
      const list = (await (await adminReq.get(BASE + "/api/v1/admin/announcements")).json()).announcements || [];
      for (const a of list) {
        if (a.title.startsWith(`E2E 公告 ${RID}`)) {
          await adminReq.delete(`${BASE}/api/v1/admin/announcements/${a.id}`);
        }
      }
      await adminReq.patch(`${BASE}/api/v1/games/${game.id}`, { data: { tags: originalTags } });
      await adminReq.delete(`${BASE}/api/v1/admin/users/${playerId}`);
    } catch (e) {
      console.log("[cleanup]", e?.message || e);
    }
    await browser.close();
  }
}

main()
  .then(() => console.log("REVIEWS / ANNOUNCEMENTS / OVERVIEW E2E PASSED"))
  .catch((e) => {
    console.error(e);
    process.exit(1);
  });
