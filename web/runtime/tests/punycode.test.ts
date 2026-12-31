import test from "node:test";
import assert from "node:assert/strict";
import { punycodeModule } from "../src/punycode.ts";
import { installShims } from "../src/nw.ts";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";

test("punycode encode/decode matches RFC 3492 vectors", () => {
  const vectors: [string, string][] = [
    ["mañana", "maana-pta"],
    ["bücher", "bcher-kva"],
    ["例え", "r8jz45g"],
    ["☃-⌘", "--dqo34k"],
    ["日本語", "wgv71a119e"],
    ["😀", "e28h"],
  ];
  for (const [unicode, encoded] of vectors) {
    assert.equal(punycodeModule.encode(unicode), encoded);
    assert.equal(punycodeModule.decode(encoded), unicode);
  }
  assert.equal(punycodeModule.toASCII("mañana.com"), "xn--maana-pta.com");
  assert.equal(punycodeModule.toUnicode("xn--maana-pta.com"), "mañana.com");
  assert.equal(punycodeModule.toASCII("example.com"), "example.com");
  assert.equal(punycodeModule.toUnicode("example.com"), "example.com");
  assert.deepEqual(punycodeModule.ucs2.decode("😀"), [0x1f600]);
  assert.equal(punycodeModule.ucs2.encode([0x1f600]), "😀");
});

test("runtime resolves punycode, _process and nw.gui without unsupported warnings", () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const warnings: string[] = [];
    const shims = installShims({ game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } }, fs, {
      quit() {},
      warn: (m) => warnings.push(m),
    });
    const punycode = shims.require("punycode");
    assert.equal(punycode.encode("mañana"), "maana-pta");
    assert.equal(shims.require("node:punycode").decode("maana-pta"), "mañana");
    assert.equal(shims.require("module").isBuiltin("punycode"), true);
    assert.equal(shims.require("module").isBuiltin("node:punycode"), true);
    assert.equal(shims.require("_process"), shims.process);
    assert.equal(shims.require("nw.gui"), shims.nw);
    assert.equal(
      warnings.some((w) => w.includes("punycode") || w.includes("_process") || w.includes("nw.gui")),
      false
    );
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});
