import test from "node:test";
import assert from "node:assert/strict";
import { en, zh, t, setRuntimeLocale, registerMessageCatalog, detectRuntimeLocale } from "../src/i18n.ts";

test("runtime catalogs stay in sync", () => {
  const enKeys = Object.keys(en).sort();
  const zhKeys = Object.keys(zh).sort();
  assert.deepEqual(zhKeys, enKeys);
  const placeholders = (text: string) => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  for (const key of enKeys as (keyof typeof en)[]) {
    assert.equal(typeof en[key], "string");
    assert.ok(en[key].length > 0, `empty English message for ${key}`);
    assert.ok(zh[key].length > 0, `missing Chinese message for ${key}`);
    assert.deepEqual(placeholders(zh[key]), placeholders(en[key]), `placeholder mismatch for ${key}`);
  }
});

test("switching locales and registering additional catalogs", () => {
  try {
    setRuntimeLocale("zh");
    assert.equal(t("Runtime settings"), "运行设置");
    setRuntimeLocale("en");
    assert.equal(t("Runtime settings"), "Runtime settings");
    registerMessageCatalog("ja", { "Runtime settings": "実行時設定" });
    setRuntimeLocale("ja-JP");
    assert.equal(t("Runtime settings"), "実行時設定");
    // Missing entries fall back to English rather than showing a raw key.
    assert.equal(t("Close"), "Close");
  } finally {
    setRuntimeLocale(null);
  }
  assert.ok(["zh", "en"].includes(detectRuntimeLocale()));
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
  } finally {
    setRuntimeLocale(null);
  }
});
