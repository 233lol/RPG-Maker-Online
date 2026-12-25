import test from "node:test";
import assert from "node:assert/strict";
import { findRuntimeParentWindow, installShimsFromParentWindow } from "../src/child_shims.ts";

test("child iframe inherits runtime shims from window.parent and ignores cross-origin windows", () => {
  const api = { boot: { game: { key: "g" }, base: "" }, version: "1" };
  const req = (name: string) => `parent-require:${name}`;
  const parentWin: any = {
    __RMO__: api,
    require: req,
    process: { platform: "browser" },
    nw: { Window: {} },
    Buffer: function FakeBuffer() {},
    __dirname: "/rpg",
    __filename: "/rpg/www/index.html",
  };
  const child: any = { opener: null, parent: parentWin };
  assert.equal(findRuntimeParentWindow(child), parentWin);
  assert.equal(installShimsFromParentWindow(child, parentWin), true);
  assert.equal(child.__RMO__, api);
  assert.equal(child.require, req);
  assert.equal(child.process, parentWin.process);
  assert.equal(child.nw, parentWin.nw);
  assert.equal(child.Buffer, parentWin.Buffer);
  assert.equal(child.__dirname, "/rpg");
  assert.equal(child.__filename, "/rpg/www/index.html");
  assert.equal(child.global, child);

  const bad: any = {
    get opener() {
      throw new Error("cross-origin opener");
    },
    get parent() {
      throw new Error("cross-origin parent");
    },
  };
  assert.equal(findRuntimeParentWindow(bad), null);
  assert.equal(installShimsFromParentWindow({}, { __RMO__: null }), false);
});
