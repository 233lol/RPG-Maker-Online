import test from "node:test";
import assert from "node:assert/strict";
import { en } from "../src/locales/en.ts";
import { ja } from "../src/locales/ja.ts";
import { zhTW } from "../src/locales/zh_tw.ts";
import { ko } from "../src/locales/ko.ts";

const placeholders = (text: string) => [...text.matchAll(/\{([A-Za-z0-9_]+)\}/g)].map((m) => m[1]).sort();

function assertLocaleCoverage(name: string, dictionary: Record<string, string>, sampleKey: string, sampleValue: string) {
  const missing: string[] = [];
  const mismatched: string[] = [];
  let converted = 0;
  for (const key of Object.keys(en)) {
    const value = dictionary[key];
    if (typeof value !== "string" || !value.trim()) {
      missing.push(key);
      continue;
    }
    const a = placeholders(key);
    const b = placeholders(value);
    if (a.length !== b.length || a.some((v, i) => v !== b[i])) mismatched.push(key);
    if (value !== key) converted++;
  }
  assert.deepEqual(missing, [], `missing ${name} entries: ${missing.slice(0, 10).join(", ")}`);
  assert.deepEqual(mismatched, [], `placeholder mismatches: ${mismatched.slice(0, 10).join(", ")}`);
  assert.ok(converted > 1000, `expected substantial conversion, got ${converted}`);
  assert.equal(dictionary[sampleKey], sampleValue);
}

test("Traditional Chinese locale covers every source key with matching placeholders", () => {
  assertLocaleCoverage("Traditional Chinese", zhTW, "游戏库", "遊戲庫");
});

test("Japanese locale covers every source key with matching placeholders", () => {
  assertLocaleCoverage("Japanese", ja, "游戏库", "ゲームライブラリ");
});

test("Korean locale covers every source key with matching placeholders", () => {
  assertLocaleCoverage("Korean", ko, "游戏库", "게임 라이브러리");
});
