import test from "node:test";
import assert from "node:assert/strict";
import { hasEsmSyntax, transformEsmToCommonJs } from "../src/esm_transform.ts";

function runTransformed(code: string, modules: Record<string, any> = {}) {
  const mod: any = { exports: {} };
  const require = (name: string) => {
    if (name in modules) return modules[name];
    throw new Error(`missing module ${name}`);
  };
  const fn = new Function("exports", "require", "module", "__rmoImport", "__rmoResolve", "__rmoMeta", transformEsmToCommonJs(code));
  const meta = { url: "file:///mod.js", dirname: "/", filename: "/mod.js", resolve: (s: string) => "file:///" + s };
  fn(
    mod.exports,
    require,
    mod,
    (name: string) => Promise.resolve(require(name)),
    (s: string) => meta.resolve(s),
    meta
  );
  return mod.exports;
}

test("ESM transform handles named, default, namespace, re-export and import.meta forms", () => {
  const dep = { value: 7, default: { name: "dep" }, extra: 9 };
  assert.equal(hasEsmSyntax("const x = 1;"), false);
  assert.equal(hasEsmSyntax("export const x = 1;"), true);
  const out = runTransformed(
    `import def, { value as v } from "./dep.js";
     import * as ns from "./dep.js";
     import "./side.js";
     export const sum = def.name + ":" + v + ":" + ns.extra;
     export { value } from "./dep.js";
     export * from "./dep.js";
     export default function answer() { return 42; }
     export const meta = import.meta.filename;`,
    { "./dep.js": dep, "./side.js": { loaded: true } }
  );
  assert.equal(out.sum, "dep:7:9");
  assert.equal(out.value, 7);
  assert.equal(out.extra, 9);
  assert.equal(out.default(), 42);
  assert.equal(out.meta, "/mod.js");
});

test("ESM transform rewrites literal dynamic import() to __rmoImport", async () => {
  const out = runTransformed(`export async function load() { const m = await import("./dep.js"); return m.value; }`, {
    "./dep.js": { value: 11 },
  });
  assert.equal(await out.load(), 11);
});
