// Verifies the admin bundle stays within size budgets and that every route
// view is still emitted as its own lazily loaded chunk.
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";
import { computeBuildVersion, SW_VERSION_PLACEHOLDER } from "./sw-version.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const dist = join(root, "dist");
const assetsDir = join(dist, "assets");

function fail(msg) {
  console.error(`bundle check failed: ${msg}`);
  process.exit(1);
}

if (!existsSync(assetsDir)) fail("dist/assets is missing; run vite build first");
const files = readdirSync(assetsDir).filter((name) => /\.(js|css)$/.test(name));
const gzipSize = (file) => gzipSync(readFileSync(join(assetsDir, file)), { level: 9 }).length;
const entries = files.map((name) => {
  const raw = statSync(join(assetsDir, name)).size;
  return { name, raw, gz: name.endsWith(".js") ? gzipSize(name) : null };
});
entries.sort((a, b) => b.raw - a.raw);

const js = entries.filter((e) => e.name.endsWith(".js"));
const css = entries.filter((e) => e.name.endsWith(".css"));
const totalJS = js.reduce((n, e) => n + e.raw, 0);
const totalCSS = css.reduce((n, e) => n + e.raw, 0);

// Per-chunk raw budgets: the entry chunk must stay small enough for a fast
// first paint on mobile/tablet; any single chunk must stay below 320 KiB.
const html = readFileSync(join(dist, "index.html"), "utf8");
const entryMatch = html.match(/<script[^>]*\bsrc="\/assets\/([^"]+\.js)"/);
if (!entryMatch) fail("entry script not found in dist/index.html");
const entry = js.find((e) => e.name === entryMatch[1]);
if (!entry) fail(`entry chunk ${entryMatch[1]} not found in dist/assets`);
const budgets = [
  ["entry JS raw", entry.raw, 260 * 1024],
  ["largest JS raw", js[0]?.raw || 0, 320 * 1024],
  ["startup JS gzip (entry + vue-vendor)", (entry.gz || 0) + (js.find((e) => /^vue-vendor-/.test(e.name))?.gz || 0), 180 * 1024],
  // Includes lazily loaded route views, locale dictionaries and Element Plus
  // component chunks; startup payload is covered separately below.
  ["total JS raw", totalJS, 1900 * 1024],
  // Element Plus base styles plus scoped CSS for the growing admin views.
  ["total CSS raw", totalCSS, 320 * 1024],
];
let bad = false;
for (const [label, value, limit] of budgets) {
  const ok = value <= limit;
  if (!ok) bad = true;
  console.log(`${ok ? "ok  " : "FAIL"} ${label}: ${(value / 1024).toFixed(1)} KiB / ${(limit / 1024).toFixed(0)} KiB`);
}

// Every route view in src/views should be split into its own async chunk.
const views = readdirSync(join(root, "src", "views")).filter((f) => f.endsWith(".vue"));
const missing = views.filter((f) => {
  const base = f.replace(/\.vue$/, "");
  return !js.some((e) => e.name.startsWith(base + "-"));
});
if (missing.length) {
  bad = true;
  console.error(`route views not split into their own chunks: ${missing.join(", ")}`);
}

// The service worker cache version must be injected from the built shell hash.
const swPath = join(dist, "sw.js");
if (!existsSync(swPath)) fail("dist/sw.js is missing");
const sw = readFileSync(swPath, "utf8");
if (sw.includes(SW_VERSION_PLACEHOLDER)) fail("dist/sw.js still contains the version placeholder");
const expectedVersion = computeBuildVersion(dist);
if (!sw.includes(`const VERSION = "${expectedVersion}"`)) {
  fail(`dist/sw.js cache version does not match the built shell hash (expected ${expectedVersion})`);
}
console.log(`ok   service worker cache version: ${expectedVersion}`);

console.log("largest chunks:");
for (const e of entries.slice(0, 8)) {
  console.log(`  ${(e.raw / 1024).toFixed(1).padStart(7)} KiB${e.gz != null ? ` (${(e.gz / 1024).toFixed(1)} KiB gz)` : ""}  ${e.name}`);
}
if (bad) process.exit(1);
