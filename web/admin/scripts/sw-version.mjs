// Injects a content-derived cache version into dist/sw.js after the Vite build
// so shell changes bust the service worker cache without manual version bumps.
import { createHash } from "node:crypto";
import { readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";

export const SW_VERSION_PLACEHOLDER = "__RMO_BUILD_VERSION__";

function listFiles(dir, base = dir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) out.push(...listFiles(full, base));
    else out.push(relative(base, full).split("\\").join("/"));
  }
  return out;
}

// Hashes every built shell file except sw.js itself and the placeholder marker.
// The result is deterministic across machines and changes whenever any bundled
// asset, HTML entry or PWA file changes.
export function computeBuildVersion(distDir) {
  const hash = createHash("sha256");
  const files = listFiles(distDir)
    .filter((rel) => rel !== "sw.js" && rel !== "placeholder.txt")
    .sort();
  for (const rel of files) {
    hash.update(rel);
    hash.update("\0");
    hash.update(readFileSync(join(distDir, rel)));
    hash.update("\0");
  }
  return "rmo-shell-" + hash.digest("hex").slice(0, 12);
}

export function injectServiceWorkerVersion(distDir) {
  const swPath = join(distDir, "sw.js");
  const sw = readFileSync(swPath, "utf8");
  if (!sw.includes(SW_VERSION_PLACEHOLDER)) {
    throw new Error(`sw.js is missing the ${SW_VERSION_PLACEHOLDER} placeholder (already injected?)`);
  }
  const version = computeBuildVersion(distDir);
  writeFileSync(swPath, sw.replaceAll(SW_VERSION_PLACEHOLDER, version));
  return version;
}
