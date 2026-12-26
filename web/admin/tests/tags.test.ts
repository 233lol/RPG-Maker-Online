import test from "node:test";
import assert from "node:assert/strict";
import {
  fallbackLocalizedTags,
  gameLocalizedTags,
  localizedTagName,
  mergeLocalizedTags,
  parseTagFilterValue,
  resolvePageLanguage,
  tagAliases,
} from "../src/tags.ts";
import { libraryStateFromQuery } from "../src/library_query.ts";

const localized = [{ key: "lovey", names: { "zh-CN": "亲热/甜蜜", "ja-JP": "ラブラブ/あまあま", "en-US": "Lovey-Dovey/Sweet" } }];

test("localized tags display the current UI language and keep aliases for matching", () => {
  assert.equal(localizedTagName(localized[0], "zh"), "亲热/甜蜜");
  assert.equal(localizedTagName(localized[0], "en"), "Lovey-Dovey/Sweet");
  assert.equal(localizedTagName(localized[0], "ja"), "ラブラブ/あまあま");
  assert.equal(localizedTagName(localized[0], "fr"), "亲热/甜蜜");
  assert.ok(tagAliases(localized[0]).has("ラブラブ/あまあま"));
  assert.ok(tagAliases(localized[0]).has("lovey-dovey/sweet"));

  const fallback = fallbackLocalizedTags("RPG, 奇幻 RPG");
  assert.deepEqual(
    fallback.map((tag) => tag.key),
    ["rpg", "奇幻"]
  );
  assert.equal(localizedTagName(fallback[0], "en"), "RPG");
  assert.deepEqual(gameLocalizedTags({ tags: "RPG 奇幻" }).length, 2);
  assert.equal(gameLocalizedTags({ tags: "RPG", localized_tags: localized })[0].key, "lovey");
});

test("multi-tag filter parsing and query arrays", () => {
  assert.deepEqual(parseTagFilterValue("RPG, 奇幻,rpg"), ["rpg", "奇幻"]);
  assert.deepEqual(libraryStateFromQuery({ tag: ["RPG", "奇幻"] }).tag, "RPG,奇幻");
});

test("mergeLocalizedTags keeps rich names for existing tags and adds manual tags", () => {
  const merged = mergeLocalizedTags(localized, "亲热/甜蜜 新标签");
  assert.equal(merged.length, 2);
  assert.equal(merged[0].names["ja-JP"], "ラブラブ/あまあま");
  assert.equal(merged[1].names.und, "新标签");
});

test("resolvePageLanguage picks the UI language with a reasonable fallback", () => {
  const page = {
    source: "dlsite",
    source_url: "https://www.dlsite.com/maniax/work/=/product_id/RJ1.html",
    languages: {
      "ja-JP": { title: "日本語", description: "", developer: "", release_date: "" },
      "en-US": { title: "English", description: "", developer: "", release_date: "" },
      "zh-CN": { title: "中文", description: "", developer: "", release_date: "" },
    },
  };
  assert.equal(resolvePageLanguage(page, "zh")?.content.title, "中文");
  assert.equal(resolvePageLanguage(page, "en")?.content.title, "English");
  assert.equal(resolvePageLanguage(page, "ja")?.content.title, "日本語");
  assert.equal(resolvePageLanguage({ ...page, languages: { "ja-JP": page.languages["ja-JP"] } }, "en")?.content.title, "日本語");
  assert.equal(resolvePageLanguage(null, "zh"), null);
});
