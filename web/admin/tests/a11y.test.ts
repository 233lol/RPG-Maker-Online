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

test("icon-only Element Plus buttons expose an aria-label", () => {
  const offenders: string[] = [];
  for (const file of walk(srcDir)) {
    if (!file.endsWith(".vue")) continue;
    const source = fs.readFileSync(file, "utf8");
    for (const m of source.matchAll(/<el-button\b([^>]*)>/g)) {
      const attrs = m[1];
      const tail = source.slice(m.index! + m[0].length);
      const close = tail.indexOf("</el-button>");
      if (close < 0) continue;
      const bodyText = tail
        .slice(0, close)
        .replace(/<[^>]+>/g, "")
        .replace(/\{\{[^}]*\}\}/g, "X")
        .trim();
      if (!bodyText && !/\baria-label\s*=/.test(attrs)) {
        offenders.push(`${path.relative(srcDir, file)}: <el-button${attrs.slice(0, 60)}>`);
      }
    }
  }
  assert.deepEqual(offenders, [], `icon-only buttons missing aria-label:\n${offenders.join("\n")}`);
});

test("coarse pointer targets keep 44px touch hit areas", () => {
  const css = fs.readFileSync(path.join(srcDir, "style.css"), "utf8");
  const coarse = css.slice(css.indexOf("@media (pointer: coarse)"));
  assert.match(coarse, /\.filter-chip,\s*\.root-chip,\s*\.filter-clear,\s*\.seg button,\s*\.auth-link\s*\{\s*min-height:\s*44px/);
  assert.match(coarse, /\.play-btn,\s*\.manage-btn\s*\{\s*height:\s*44px !important/);
  const library = fs.readFileSync(path.join(srcDir, "views/LibraryView.vue"), "utf8");
  assert.match(library, /@media \(pointer: coarse\)\s*\{\s*\.fav-btn\s*\{[^}]*width:\s*44px;\s*height:\s*44px;/s);
  const app = fs.readFileSync(path.join(srcDir, "App.vue"), "utf8");
  assert.match(app, /@media \(pointer: coarse\)\s*\{\s*\.ann-close\s*\{[^}]*width:\s*44px;\s*height:\s*44px;/s);
});

test("shell provides skip link, main landmark target and live route announcement", () => {
  const app = fs.readFileSync(path.join(srcDir, "App.vue"), "utf8");
  assert.match(app, /class="skip-link"[^>]*href="#rmo-main"/);
  assert.match(app, /<main[^>]*id="rmo-main"[^>]*ref="mainEl"[^>]*tabindex="-1"/);
  assert.match(app, /aria-live="polite"/);
  assert.match(app, /aria-atomic="true"/);
});
