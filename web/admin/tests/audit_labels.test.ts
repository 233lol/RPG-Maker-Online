import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");

function walkGo(dir: string): string[] {
  const out: string[] = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walkGo(full));
    else if (entry.name.endsWith(".go") && !entry.name.endsWith("_test.go")) out.push(full);
  }
  return out;
}

function serverAuditActions(): string[] {
  const actions = new Set<string>();
  for (const file of walkGo(path.join(repoRoot, "internal/app"))) {
    const source = fs.readFileSync(file, "utf8");
    for (const m of source.matchAll(/\.audit\(\s*[^\n]*?,\s*"([a-z][a-z0-9_]*)"\s*,/g)) actions.add(m[1]);
    for (const m of source.matchAll(/AddAudit\(\s*[^\n]*?,\s*"([a-z][a-z0-9_]*)"\s*,/g)) actions.add(m[1]);
    for (const m of source.matchAll(/handleSnapshotsBatchDelete\([^\n]*?"([a-z][a-z0-9_]*)"\s*,/g)) actions.add(m[1]);
  }
  return [...actions].sort();
}

test("every server audit action has a frontend label", () => {
  const labels = fs.readFileSync(path.join(repoRoot, "web/admin/src/labels.ts"), "utf8");
  const defined = new Set<string>();
  for (const m of labels.matchAll(/^\s*([a-z][a-z0-9_]*):\s*"/gm)) defined.add(m[1]);
  const actions = serverAuditActions();
  // Guard the extractor itself: known recent actions must be discovered.
  for (const expected of [
    "game_runtime_config",
    "events_clear",
    "user_import",
    "save_batch_delete",
    "snapshot_batch_delete",
    "admin_snapshot_batch_delete",
  ]) {
    assert.ok(actions.includes(expected), `audit action extractor missed ${expected}`);
  }
  const missing = actions.filter((action) => !defined.has(action));
  assert.deepEqual(missing, [], `server audit actions without frontend labels: ${missing.join(", ")}`);
});
