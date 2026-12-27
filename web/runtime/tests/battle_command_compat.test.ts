import test from "node:test";
import assert from "node:assert/strict";
import { installBattleCommandImageCompat, resolveBattleCommandImageName } from "../src/battle_command_compat.ts";

test("translated battle command image names map back to canonical SoR assets", () => {
  const dict = { 攻撃: "攻击", 防御: "防御", アイテム: "道具", 逃げる: "逃跑", 必殺技: "必杀技" };
  assert.equal(resolveBattleCommandImageName("Com_攻击", dict), "Com_kougeki");
  assert.equal(resolveBattleCommandImageName("Com_攻击_disabled", dict), "Com_kougeki_disabled");
  assert.equal(resolveBattleCommandImageName("Com_攻撃", dict), "Com_kougeki");
  assert.equal(resolveBattleCommandImageName("Com_道具_disabled", dict), "Com_item_disabled");
  assert.equal(resolveBattleCommandImageName("Com_逃跑", dict), "Com_nigeru");
  assert.equal(resolveBattleCommandImageName("Com_必杀技", dict), "Com_hissatsuwaza");
  // Works without the translation dictionary via built-in fallbacks.
  assert.equal(resolveBattleCommandImageName("Com_攻击"), "Com_kougeki");
  // Original and unknown names pass through unchanged.
  assert.equal(resolveBattleCommandImageName("Com_kougeki"), "Com_kougeki");
  assert.equal(resolveBattleCommandImageName("Layout"), "Layout");
  assert.equal(resolveBattleCommandImageName(null), null);
});

test("installBattleCommandImageCompat wraps ImageManager once scripts are ready", () => {
  const timeouts: Array<{ fn: () => void; cleared: boolean }> = [];
  const intervals: Array<{ fn: () => void; cleared: boolean }> = [];
  const win: any = {
    setTimeout(fn: () => void) {
      const entry = { fn, cleared: false };
      timeouts.push(entry);
      return entry;
    },
    clearTimeout(entry: any) {
      if (entry) entry.cleared = true;
    },
    setInterval(fn: () => void) {
      const entry = { fn, cleared: false };
      intervals.push(entry);
      return entry;
    },
    clearInterval(entry: any) {
      if (entry) entry.cleared = true;
    },
    addEventListener() {},
  };
  const doc = { addEventListener() {} };
  installBattleCommandImageCompat(win, doc);
  const requested: string[] = [];
  win.ImageManager = {
    loadBattleCommandSprite(name: string) {
      requested.push(name);
      return name;
    },
  };
  win.TranslationManager = { _dict: { 攻撃: "攻击" } };
  timeouts[0].fn();
  assert.equal(win.ImageManager.loadBattleCommandSprite("Com_攻击_disabled"), "Com_kougeki_disabled");
  assert.equal(win.ImageManager.loadBattleCommandSprite("Com_魔法"), "Com_mahou");
  assert.equal(win.ImageManager.loadBattleCommandSprite("Layout"), "Layout");
  assert.deepEqual(requested, ["Com_kougeki_disabled", "Com_mahou", "Layout"]);
  assert.equal(win.ImageManager.loadBattleCommandSprite.__rmoBattleCommandAliases, true);
  assert.equal(intervals[0].cleared, true, "polling stops after patching");
  // Installing again keeps the existing wrapper.
  installBattleCommandImageCompat(win, doc);
  assert.equal(win.ImageManager.loadBattleCommandSprite("Com_道具"), "Com_item");
  assert.equal(requested.length, 4);
});
