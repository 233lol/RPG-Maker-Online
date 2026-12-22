import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const srcDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../src");

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.name === "node_modules" || entry.name === "dist") continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walk(full));
    else if (/\.(vue|ts)$/.test(entry.name)) out.push(full);
  }
  return out;
}

function enDictionaryKeys(source: string): Set<string> {
  const start = source.indexOf("const en:");
  const end = source.indexOf("export function t");
  assert.ok(start >= 0 && end > start, "en dictionary block must exist");
  const body = source.slice(start, end);
  const keys = new Set<string>();
  for (const m of body.matchAll(/^\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([^\s"'/:][^:]*?))\s*:/gm)) {
    const raw = m[1] ?? m[2] ?? m[3] ?? "";
    keys.add(raw.replace(/\\"/g, '"').replace(/\\\\/g, "\\"));
  }
  return keys;
}

function literalTranslationKeys(source: string): string[] {
  const keys: string[] = [];
  for (const m of source.matchAll(/\bt\(\s*"((?:[^"\\]|\\.)*)"/g)) {
    keys.push(m[1].replace(/\\"/g, '"').replace(/\\\\/g, "\\"));
  }
  for (const m of source.matchAll(/\bt\(\s*'((?:[^'\\]|\\.)*)'/g)) {
    keys.push(m[1].replace(/\\'/g, "'").replace(/\\\\/g, "\\"));
  }
  for (const m of source.matchAll(/\bt\(\s*`([^`$]*)`/g)) {
    keys.push(m[1]);
  }
  return keys;
}

test("every literal t() key and shared label/title has an English translation", () => {
  const existing = enDictionaryKeys(fs.readFileSync(path.join(srcDir, "i18n.ts"), "utf8"));
  const used = new Set<string>();
  for (const file of walk(srcDir)) {
    if (file.endsWith("i18n.ts")) continue;
    for (const key of literalTranslationKeys(fs.readFileSync(file, "utf8"))) used.add(key);
  }
  // Keys passed indirectly through t(variable).
  const router = fs.readFileSync(path.join(srcDir, "router.ts"), "utf8");
  for (const m of router.matchAll(/title:\s*"([^"]+)"/g)) used.add(m[1]);
  const labels = fs.readFileSync(path.join(srcDir, "labels.ts"), "utf8");
  for (const m of labels.matchAll(/^\s*\w+:\s*"([^"]+)"/gm)) used.add(m[1]);
  const announcements = fs.readFileSync(path.join(srcDir, "views/AdminAnnouncementsView.vue"), "utf8");
  for (const m of announcements.matchAll(/^\s*(?:info|success|warning|error):\s*"([^"]+)"/gm)) used.add(m[1]);

  const missing = [...used].filter((key) => !existing.has(key)).sort();
  assert.deepEqual(missing, [], `missing English translations: ${missing.join(", ")}`);
});

test("no hardcoded Chinese remains in Vue templates outside t()", () => {
  const offenders: string[] = [];
  for (const file of walk(srcDir)) {
    if (!file.endsWith(".vue")) continue;
    const source = fs.readFileSync(file, "utf8");
    const start = source.indexOf("<template>");
    const end = source.lastIndexOf("</template>");
    if (start < 0 || end <= start) continue;
    const template = source.slice(start + "<template>".length, end);
    const staticText = template
      .replace(/:[\w-]+="[^"]*"/g, "")
      .replace(/\{\{[\s\S]*?\}\}/g, "")
      .replace(/<!--[\s\S]*?-->/g, "");
    const line = staticText.split("\n").find((l) => /[\u4e00-\u9fff]/.test(l));
    if (line !== undefined) offenders.push(`${path.relative(srcDir, file)}: ${line.trim()}`);
  }
  assert.deepEqual(offenders, [], `untranslated template text:\n${offenders.join("\n")}`);
});
