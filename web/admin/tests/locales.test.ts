import test from "node:test";
import assert from "node:assert/strict";
import { en } from "../src/locales/en.ts";
import { zhTW } from "../src/locales/zh_tw.ts";

test("Traditional Chinese locale covers every source key with matching placeholders", () => {
  const placeholders = (text: string) => [...text.matchAll(/\{([A-Za-z0-9_]+)\}/g)].map((m) => m[1]).sort();
  const missing: string[] = [];
  const mismatched: string[] = [];
  let converted = 0;
  for (const key of Object.keys(en)) {
    const value = zhTW[key];
    if (typeof value !== "string" || !value.trim()) {
      missing.push(key);
      continue;
    }
    const a = placeholders(key);
    const b = placeholders(value);
    if (a.length !== b.length || a.some((v, i) => v !== b[i])) mismatched.push(key);
    if (value !== key) converted++;
  }
  assert.deepEqual(missing, [], `missing Traditional Chinese entries: ${missing.slice(0, 10).join(", ")}`);
  assert.deepEqual(mismatched, [], `placeholder mismatches: ${mismatched.slice(0, 10).join(", ")}`);
  assert.ok(converted > 1000, `expected substantial conversion, got ${converted}`);
  assert.equal(zhTW["游戏库"], "遊戲庫");
});
