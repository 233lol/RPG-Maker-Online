import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { en, enAdmin, enCore, enExtra, enSaves } from "../src/locales/en.ts";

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
  const existing = new Set(Object.keys(en));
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

test("English translations preserve every {placeholder} from the Chinese source", () => {
  const placeholders = (text: string) => [...text.matchAll(/\{([A-Za-z0-9_]+)\}/g)].map((m) => m[1]).sort();
  const mismatched: string[] = [];
  for (const [zh, english] of Object.entries(en)) {
    const a = placeholders(zh);
    const b = placeholders(english);
    if (a.length !== b.length || a.some((v, i) => v !== b[i])) {
      mismatched.push(`${zh} -> ${english}`);
    }
  }
  assert.deepEqual(mismatched, [], `placeholder mismatches:\n${mismatched.join("\n")}`);
});

test("locale domain files do not define duplicate translation keys", () => {
  const parts = [enCore, enAdmin, enSaves, enExtra];
  const total = parts.reduce((n, part) => n + Object.keys(part).length, 0);
  assert.equal(Object.keys(en).length, total, "duplicate keys across locales/en/*.ts");
  for (const part of parts) {
    for (const [key, value] of Object.entries(part)) {
      assert.equal(typeof value, "string", `non-string translation for ${key}`);
      assert.notEqual(value.trim(), "", `empty translation for ${key}`);
    }
  }
});
