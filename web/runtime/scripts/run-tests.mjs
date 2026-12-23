import { build } from "esbuild";
import fs from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";

const testsDir = "tests";
const outDir = ".test-dist";
const coverage = process.argv.includes("--coverage");

fs.rmSync(outDir, { recursive: true, force: true });
const entryPoints = {};
for (const name of fs
  .readdirSync(testsDir)
  .filter((f) => f.endsWith(".test.ts"))
  .sort()) {
  entryPoints[name.replace(/\.test\.ts$/, "")] = path.join(testsDir, name);
}
await build({
  entryPoints,
  bundle: true,
  platform: "node",
  format: "esm",
  outdir: outDir,
  logLevel: "warning",
});
const files = fs
  .readdirSync(outDir)
  .filter((f) => f.endsWith(".js"))
  .sort()
  .map((f) => path.join(outDir, f));
const args = ["--test"];
if (coverage) {
  args.push(
    "--experimental-test-coverage",
    "--test-coverage-include=.test-dist/*.js",
    "--test-coverage-lines=58",
    "--test-coverage-functions=48",
    "--test-coverage-branches=64"
  );
}
args.push(...files);
const result = spawnSync(process.execPath, args, { stdio: "inherit" });
process.exit(result.status ?? 1);
