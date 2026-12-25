#!/usr/bin/env node
// Enforces a minimum total Go statement coverage from a `go tool cover` profile.
// Usage: node scripts/check-go-coverage.mjs coverage.out [minimum-percent]
// The minimum can also be configured with RMO_GO_COVERAGE_MIN (default 70).
import { execFileSync } from "node:child_process";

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
if (total + 1e-9 < minimum) {
  console.error(`Go coverage ${total.toFixed(1)}% is below the required ${minimum}%`);
  process.exit(1);
}
