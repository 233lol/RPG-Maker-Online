import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { en, zh, t, setRuntimeLocale, registerMessageCatalog, detectRuntimeLocale, type MessageKey } from "../src/i18n.ts";
import { ja } from "../src/i18n_ja.ts";
import { zh_tw as zhTW } from "../src/i18n_zh_tw.ts";
import { ko as koCatalog } from "../src/i18n_ko.ts";

const placeholders = (text: string) => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();

test("runtime catalogs stay in sync", () => {
  const catalogs: [string, Record<MessageKey, string>][] = [
    ["zh", zh],
    ["ja", ja],
    ["zh-TW", zhTW],
    ["ko", koCatalog],
  ];
  const enKeys = Object.keys(en).sort();
  for (const [name, catalog] of catalogs) {
    assert.deepEqual(Object.keys(catalog).sort(), enKeys, `${name} key list differs`);
    for (const key of enKeys as MessageKey[]) {
      assert.equal(typeof en[key], "string");
      assert.ok(en[key].length > 0, `empty English message for ${key}`);
      assert.ok(String(catalog[key] ?? "").length > 0, `missing ${name} message for ${key}`);
      assert.deepEqual(placeholders(catalog[key]), placeholders(en[key]), `${name} placeholder mismatch for ${key}`);
    }
  }
});

test("runtime locale source files define no duplicate keys", () => {
  const dir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../src");
  for (const file of ["i18n.ts", "i18n_ja.ts", "i18n_zh_tw.ts", "i18n_ko.ts"]) {
    const source = fs.readFileSync(path.join(dir, file), "utf8");
    for (const block of source.matchAll(/^(?:export )?const (en|zh|ja|zh_tw|ko)\b[^=\n]*=\s*\{/gm)) {
      const start = block.index! + block[0].length;
      const endConst = source.indexOf("\n} as const;", start);
      const endPlain = source.indexOf("\n};", start);
      const ends = [endConst, endPlain].filter((index) => index >= 0);
      const body = source.slice(start, Math.min(...ends));
      const seen = new Set<string>();
      const duplicates = new Set<string>();
      for (const match of body.matchAll(/^ {2}("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[A-Za-z_][\w ]*)\s*:/gm)) {
        const key = match[1];
        if (seen.has(key)) duplicates.add(key);
        seen.add(key);
      }
      assert.deepEqual([...duplicates], [], `${file} ${block[1]} contains duplicate catalog keys`);
    }
  }
});

test("switching locales and registering additional catalogs", () => {
  try {
    setRuntimeLocale("zh");
    assert.equal(t("Runtime settings"), "运行设置");
    setRuntimeLocale("en");
    assert.equal(t("Runtime settings"), "Runtime settings");
    setRuntimeLocale("ja-JP");
    assert.equal(t("Runtime settings"), "ランタイム設定");
    setRuntimeLocale("zh-TW");
    assert.equal(t("Runtime settings"), "運行設定");
    setRuntimeLocale("ko-KR");
    assert.equal(t("Runtime settings"), "런타임 설정");
    setRuntimeLocale("zh-Hant-HK");
    assert.equal(t("Runtime settings"), "運行設定");

    // A newly registered partial locale overrides its keys and falls back to English.
    registerMessageCatalog("xx-YY", { "Runtime settings": "XX settings" });
    setRuntimeLocale("xx-YY");
    assert.equal(t("Runtime settings"), "XX settings");
    assert.equal(t("Close"), "Close");
  } finally {
    setRuntimeLocale(null);
  }
  assert.ok(["zh", "en", "ja", "zh-TW", "ko"].includes(detectRuntimeLocale()));
});

test("detectRuntimeLocale maps browser languages to shipped locales", () => {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  const cases: [string[], string][] = [
    [["ja-JP", "en-US"], "ja"],
    [["zh-TW"], "zh-TW"],
    [["zh-Hant-HK"], "zh-TW"],
    [["zh-CN"], "zh"],
    [["en-GB"], "en"],
    [["ko-KR"], "ko"],
    [["fr-FR"], "zh"],
  ];
  try {
    for (const [languages, want] of cases) {
      Object.defineProperty(globalThis, "navigator", {
        value: { languages, language: languages[0] },
        configurable: true,
        writable: true,
      });
      assert.equal(detectRuntimeLocale(), want, `detectRuntimeLocale(${languages.join(",")})`);
    }
  } finally {
    if (descriptor) Object.defineProperty(globalThis, "navigator", descriptor);
    else delete (globalThis as any).navigator;
  }
});

test("named placeholders interpolate and survive missing variables", () => {
  try {
    setRuntimeLocale("en");
    assert.equal(
      t("{count} more save conflicts will appear after this one. ", { count: 2 }),
      "2 more save conflicts will appear after this one. "
    );
    assert.ok(t("{count} more save conflicts will appear after this one. ").includes("{count}"));
    setRuntimeLocale("zh");
    assert.equal(
      t('Plugin storage key "{label}" changed in the cloud.\n\nLocal: {local}\nCloud: {cloud}', {
        label: "k",
        local: "a",
        cloud: "b",
      }),
      '插件存储键 "k" 在云端已被修改。\n\n本地：a\n云端：b'
    );
    setRuntimeLocale("ja");
    assert.equal(
      t('Plugin storage key "{label}" changed in the cloud.\n\nLocal: {local}\nCloud: {cloud}', {
        label: "k",
        local: "a",
        cloud: "b",
      }),
      "プラグインストレージのキー「k」がクラウドで変更されました。\n\nローカル: a\nクラウド: b"
    );
  } finally {
    setRuntimeLocale(null);
  }
});
