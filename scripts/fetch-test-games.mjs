// Downloads the real MV/MZ games used for E2E testing into a gitignored cache.
//
//   node scripts/fetch-test-games.mjs            # local: reuse cache when valid
//   node scripts/fetch-test-games.mjs --refresh  # force a fresh download (CI)
//   node scripts/fetch-test-games.mjs --list     # list manifest entries
//   RMO_TEST_GAMES_DIR=/path/to/cache node scripts/fetch-test-games.mjs
//
// Game files are never committed. Each entry is pinned to a commit or SHA-256
// in tests/fixtures/real-games.json and extracted atomically, so an interrupted
// download cannot leave a half-populated game directory behind.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { Readable } from "node:stream";
import { pipeline } from "node:stream/promises";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const manifestPath = path.join(repoRoot, "tests", "fixtures", "real-games.json");
const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
const args = new Set(process.argv.slice(2));
const refresh = args.has("--refresh");
const listOnly = args.has("--list");
const only = [...args]
  .filter((a) => a.startsWith("--only="))
  .flatMap((a) => a.slice("--only=".length).split(","))
  .map((s) => s.trim())
  .filter(Boolean);
const cacheDir = path.resolve(process.env.RMO_TEST_GAMES_DIR || path.join(repoRoot, "test-games"));
const stampsDir = path.join(cacheDir, ".stamps");

if (args.has("--help") || args.has("-h")) {
  console.log(`Usage: node scripts/fetch-test-games.mjs [--refresh] [--list] [--only=id1,id2]

Cache directory: ${cacheDir}
Override with RMO_TEST_GAMES_DIR.`);
  process.exit(0);
}

function log(msg) {
  console.log(`[test-games] ${msg}`);
}

function fail(msg) {
  console.error(`[test-games] ${msg}`);
  process.exit(1);
}

function hasGameFiles(dir, engine) {
  const core = engine === "mv" ? "js/rpg_core.js" : "js/rmmz_core.js";
  return fs.existsSync(path.join(dir, "index.html")) && fs.existsSync(path.join(dir, core));
}

function run(cmd, cmdArgs, opts = {}) {
  const res = spawnSync(cmd, cmdArgs, { encoding: "utf8", ...opts });
  if (res.error) throw new Error(`${cmd} failed to start: ${res.error.message}`);
  if (res.status !== 0) {
    const detail = [res.stdout, res.stderr].filter(Boolean).join("\n").trim();
    throw new Error(`${cmd} ${cmdArgs.join(" ")} exited with ${res.status ?? res.signal}${detail ? `\n${detail}` : ""}`);
  }
  return res;
}

async function fetchToFile(url, dest, { attempts = 3 } = {}) {
  let lastErr;
  for (let attempt = 1; attempt <= attempts; attempt++) {
    try {
      const res = await fetch(url, {
        redirect: "follow",
        headers: { "User-Agent": "rmo-test-games-fetcher" },
        signal: AbortSignal.timeout(10 * 60 * 1000),
      });
      if (!res.ok || !res.body) throw new Error(`HTTP ${res.status} ${res.statusText} for ${url}`);
      await pipeline(Readable.fromWeb(res.body), fs.createWriteStream(dest));
      return;
    } catch (err) {
      lastErr = err;
      fs.rmSync(dest, { force: true });
      if (attempt < attempts) {
        log(`download attempt ${attempt} failed (${err.message}); retrying...`);
        await new Promise((r) => setTimeout(r, 1500 * attempt));
      }
    }
  }
  throw lastErr;
}

async function sha256File(file) {
  const hash = crypto.createHash("sha256");
  for await (const chunk of fs.createReadStream(file)) hash.update(chunk);
  return hash.digest("hex");
}

function extractZip(zipPath, destDir) {
  fs.mkdirSync(destDir, { recursive: true });
  if (process.platform === "win32") {
    run(
      "powershell",
      ["-NoProfile", "-Command", "Expand-Archive -LiteralPath $env:RMO_TEST_ZIP -DestinationPath $env:RMO_TEST_DEST -Force"],
      { env: { ...process.env, RMO_TEST_ZIP: zipPath, RMO_TEST_DEST: destDir } }
    );
    return;
  }
  run("unzip", ["-q", zipPath, "-d", destDir]);
}

function fetchZip(game, tmpBase, stagingSource) {
  const src = game.source;
  const zipPath = path.join(tmpBase, `${game.id}.zip`);
  return (async () => {
    log(`${game.id}: downloading ${src.url}`);
    await fetchToFile(src.url, zipPath);
    const actual = await sha256File(zipPath);
    if (actual !== src.sha256) {
      throw new Error(`${game.id}: SHA-256 mismatch (expected ${src.sha256}, got ${actual})`);
    }
    const extractDir = path.join(tmpBase, "extract");
    log(`${game.id}: extracting archive`);
    extractZip(zipPath, extractDir);
    const stripped = src.strip ? path.join(extractDir, src.strip) : extractDir;
    if (!fs.existsSync(stripped)) throw new Error(`${game.id}: archive did not contain ${src.strip || "."}`);
    fs.cpSync(stripped, stagingSource, { recursive: true });
  })();
}

function fetchGitSparse(game, tmpBase, stagingSource) {
  const src = game.source;
  const cloneDir = path.join(tmpBase, "clone");
  return (async () => {
    log(`${game.id}: fetching ${src.repo} @ ${src.commit.slice(0, 12)} (sparse: ${src.path})`);
    fs.mkdirSync(cloneDir, { recursive: true });
    run("git", ["init", "-q"], { cwd: cloneDir });
    run("git", ["remote", "add", "origin", src.repo], { cwd: cloneDir });
    run("git", ["fetch", "-q", "--depth", "1", "--filter=blob:none", "origin", src.commit], { cwd: cloneDir });
    run("git", ["sparse-checkout", "init", "--cone"], { cwd: cloneDir });
    run("git", ["sparse-checkout", "set", "--skip-checks", src.path], { cwd: cloneDir });
    run("git", ["checkout", "-q", "FETCH_HEAD"], { cwd: cloneDir });
    const head = run("git", ["rev-parse", "HEAD"], { cwd: cloneDir }).stdout.trim();
    if (head !== src.commit) throw new Error(`${game.id}: checkout ${head} does not match pinned ${src.commit}`);
    const gameDir = path.join(cloneDir, ...src.path.split("/"));
    if (!fs.existsSync(path.join(gameDir, "index.html"))) {
      throw new Error(`${game.id}: ${src.path} did not contain index.html`);
    }
    fs.cpSync(gameDir, stagingSource, { recursive: true });
  })();
}

function makeWritableTree(root) {
  if (!fs.existsSync(root)) return;
  const walk = (p) => {
    let stat;
    try {
      stat = fs.lstatSync(p);
    } catch {
      return;
    }
    if (stat.isDirectory()) {
      try {
        fs.chmodSync(p, 0o755);
      } catch {}
      for (const name of fs.readdirSync(p)) walk(path.join(p, name));
    } else if (stat.isFile()) {
      try {
        fs.chmodSync(p, 0o644);
      } catch {}
    }
  };
  walk(root);
}

function stampFor(game) {
  return { version: manifest.version, id: game.id, engine: game.engine, source: game.source };
}

function readStamp(id) {
  const file = path.join(stampsDir, `${id}.json`);
  try {
    return JSON.parse(fs.readFileSync(file, "utf8"));
  } catch {
    return null;
  }
}

function writeStamp(game) {
  fs.mkdirSync(stampsDir, { recursive: true });
  const file = path.join(stampsDir, `${game.id}.json`);
  const tmp = `${file}.tmp-${process.pid}`;
  fs.writeFileSync(tmp, JSON.stringify(stampFor(game), null, 2) + "\n");
  fs.renameSync(tmp, file);
}

function sameSource(a, b) {
  if (!a || !b) return false;
  const normalize = (s) => {
    const { kind, repo, commit, path: p, url, sha256, strip } = s;
    return { kind, repo, commit, path: p, url, sha256, strip };
  };
  return JSON.stringify(normalize(a)) === JSON.stringify(normalize(b));
}

async function ensureGame(game) {
  const target = path.join(cacheDir, game.id);
  const stamp = readStamp(game.id);
  if (
    !refresh &&
    stamp &&
    stamp.version === manifest.version &&
    stamp.engine === game.engine &&
    sameSource(stamp.source, game.source) &&
    hasGameFiles(target, game.engine)
  ) {
    log(`${game.id} (${game.engine}): cache hit ${target}`);
    return target;
  }

  fs.mkdirSync(cacheDir, { recursive: true });
  const tmpBase = path.join(cacheDir, `.tmp-${game.id}-${process.pid}-${Date.now()}`);
  const staging = path.join(tmpBase, "game");
  fs.mkdirSync(staging, { recursive: true });
  try {
    if (game.source.kind === "zip") await fetchZip(game, tmpBase, staging);
    else if (game.source.kind === "git-sparse") await fetchGitSparse(game, tmpBase, staging);
    else throw new Error(`${game.id}: unknown source kind ${game.source.kind}`);
    if (!hasGameFiles(staging, game.engine)) {
      throw new Error(`${game.id}: downloaded files are missing index.html or engine core`);
    }
    // Zip extraction can preserve read-only directory modes; normalize so the
    // cache can be replaced or deleted later (especially on Windows).
    makeWritableTree(staging);
    const backup = path.join(cacheDir, `.old-${game.id}-${process.pid}-${Date.now()}`);
    if (fs.existsSync(target)) fs.renameSync(target, backup);
    try {
      fs.renameSync(staging, target);
    } catch (err) {
      if (fs.existsSync(backup) && !fs.existsSync(target)) fs.renameSync(backup, target);
      throw err;
    }
    fs.rmSync(backup, { recursive: true, force: true });
    writeStamp(game);
    log(`${game.id} (${game.engine}): ready at ${target}`);
    return target;
  } finally {
    makeWritableTree(tmpBase);
    fs.rmSync(tmpBase, { recursive: true, force: true });
  }
}

const games = manifest.games.filter((g) => !only.length || only.includes(g.id));
if (!games.length) fail(`no games matched --only=${only.join(",")}`);
if (listOnly) {
  for (const g of manifest.games) {
    const src = g.source;
    console.log(`${g.id}\t${g.engine}\t${src.kind === "zip" ? src.url : `${src.repo} @ ${src.commit}`}`);
  }
  process.exit(0);
}

for (const game of games) {
  try {
    await ensureGame(game);
  } catch (err) {
    fail(`${game.id}: ${err.message}`);
  }
}
log(`cache: ${cacheDir}`);
