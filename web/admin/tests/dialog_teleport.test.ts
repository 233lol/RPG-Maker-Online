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
    else if (entry.name.endsWith(".vue")) out.push(full);
  }
  return out;
}

function elementTags(source: string, name: string): string[] {
  const tags: string[] = [];
  const open = `<${name}`;
  let i = 0;
  while ((i = source.indexOf(open, i)) >= 0) {
    const next = source[i + open.length] || "";
    if (!/[\s/>]/.test(next)) {
      i += open.length;
      continue;
    }
    let quote = "";
    let j = i + open.length;
    for (; j < source.length; j++) {
      const ch = source[j];
      if (quote) {
        if (ch === quote) quote = "";
      } else if (ch === '"' || ch === "'") {
        quote = ch;
      } else if (ch === ">") {
        break;
      }
    }
    tags.push(source.slice(i, j + 1));
    i = j + 1;
  }
  return tags;
}

test("every Element Plus dialog teleports to body so page scroll/transforms cannot offset it", () => {
  const offenders: string[] = [];
  for (const file of walk(srcDir)) {
    const source = fs.readFileSync(file, "utf8");
    for (const tag of elementTags(source, "el-dialog")) {
      if (!/\bappend-to-body\b/.test(tag)) {
        offenders.push(`${path.relative(srcDir, file)}: ${tag.split("\n")[0].slice(0, 90)}`);
      }
    }
  }
  assert.deepEqual(offenders, [], `el-dialog missing append-to-body:\n${offenders.join("\n")}`);
});
