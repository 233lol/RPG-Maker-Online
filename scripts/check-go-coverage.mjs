#!/usr/bin/env node
// Enforces minimum Go statement coverage from a `go tool cover` profile:
// a total floor plus higher per-module floors for self-contained pure packages.
// Usage: node scripts/check-go-coverage.mjs coverage.out [minimum-percent]
// The total minimum can also be configured with RMO_GO_COVERAGE_MIN (default 70).
import { execFileSync } from "node:child_process";
import fs from "node:fs";

// Pure modules keep higher floors than the global 70% minimum so parser and
// crypto regressions show up early. Values track current coverage with a small
// safety margin; raise them when the baselines improve.
const PACKAGE_MINIMUMS = {
  "internal/savemeta": 95,
  "internal/packfmt": 82,
  "internal/backupcrypto": 78,
  "internal/gamemeta": 72,
  "internal/otp": 88,
  "internal/clientip": 94,
  "internal/localpath": 94,
  "internal/lrucache": 95,
  "internal/ratelimit": 82,
  "internal/singleflight": 98,
  "internal/quickack": 80,
  "internal/gamequery": 95,
  "internal/savecrypto": 86,
  "internal/nodeproto": 45,
  "internal/diskfree": 60,
};

const profile = process.argv[2] || "coverage.out";
const rawMinimum = process.env.RMO_GO_COVERAGE_MIN ?? process.argv[3] ?? "70";
const minimum = Number(rawMinimum);
if (!Number.isFinite(minimum) || minimum < 0 || minimum > 100) {
  console.error(`Invalid coverage minimum: ${rawMinimum}`);
  process.exit(2);
}

let output;
try {
  output = execFileSync("go", ["tool", "cover", `-func=${profile}`], { encoding: "utf8" });
} catch (err) {
  console.error(`Failed to read coverage profile ${profile}: ${err.message}`);
  process.exit(2);
}
const match = output.match(/^total:\s+\(statements\)\s+([\d.]+)%/m);
if (!match) {
  console.error("Could not find the total coverage line in go tool cover output");
  process.exit(2);
}
const total = Number(match[1]);
console.log(`Go statement coverage: ${total.toFixed(1)}% (minimum ${minimum}%)`);
let failed = false;
if (total + 1e-9 < minimum) {
  console.error(`Go coverage ${total.toFixed(1)}% is below the required ${minimum}%`);
  failed = true;
}

// Parse the profile directly for per-package statement coverage.
const stats = new Map();
for (const raw of fs.readFileSync(profile, "utf8").split(/\r?\n/)) {
  const line = raw.trim();
  if (!line || line.startsWith("mode:")) continue;
  const fields = line.split(/\s+/);
  if (fields.length !== 3) continue;
  const [loc, numStmtsRaw, countRaw] = fields;
  const numStmts = Number(numStmtsRaw);
  const count = Number(countRaw);
  if (!Number.isFinite(numStmts) || !Number.isFinite(count)) continue;
  const match = /(?:^|\/)(internal\/[^/]+)\//.exec(loc);
  if (!match) continue;
  const pkg = match[1];
  const entry = stats.get(pkg) || { total: 0, covered: 0 };
  entry.total += numStmts;
  if (count > 0) entry.covered += numStmts;
  stats.set(pkg, entry);
}
for (const [pkg, min] of Object.entries(PACKAGE_MINIMUMS)) {
  const entry = stats.get(pkg);
  if (!entry || entry.total === 0) {
    console.error(`Missing coverage data for ${pkg} (required minimum ${min}%)`);
    failed = true;
    continue;
  }
  const pct = (entry.covered / entry.total) * 100;
  const ok = pct + 1e-9 >= min;
  console.log(`${pkg}: ${pct.toFixed(1)}% (minimum ${min}%)${ok ? "" : " -- FAILED"}`);
  if (!ok) failed = true;
}
if (failed) process.exit(1);
