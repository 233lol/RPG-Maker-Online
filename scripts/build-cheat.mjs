// Builds the cheat UI assets inside the third_party/cheat-ui submodule.
// The generated files are embedded into rmo.exe by Go (see embed.go).
//
//   pnpm run build:cheat         build only when generated assets are missing
//   pnpm run build:cheat:force   always rebuild after a submodule update
import { existsSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const submodule = join(root, "third_party", "cheat-ui");
const builtEntry = join(submodule, "cheat-engine", "www", "cheat", "init", "import.js");
const force = process.argv.includes("--force");

if (!existsSync(join(submodule, "package.json"))) {
  console.error("[cheat] Submodule third_party/cheat-ui is missing.");
  console.error("        Run: git submodule update --init --recursive");
  process.exit(1);
}

if (existsSync(builtEntry) && !force) {
  console.log("[cheat] Using existing built cheat UI assets (pnpm run build:cheat:force to rebuild).");
  process.exit(0);
}

function run(args) {
  const res = spawnSync("pnpm", args, { cwd: root, stdio: "inherit", shell: process.platform === "win32" });
  if (res.error) {
    console.error("[cheat] Failed to run pnpm:", res.error.message);
    process.exit(1);
  }
  if (res.status !== 0) process.exit(res.status ?? 1);
}

if (!existsSync(join(submodule, "node_modules"))) {
  run(["--dir", "third_party/cheat-ui", "install"]);
}
run(["--dir", "third_party/cheat-ui", "run", "build:cheat"]);

if (!existsSync(builtEntry)) {
  console.error("[cheat] Build finished but init/import.js is still missing:", builtEntry);
  process.exit(1);
}
console.log("[cheat] Cheat UI assets built:", builtEntry);
