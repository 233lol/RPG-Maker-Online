import test from "node:test";
import assert from "node:assert/strict";
import { installShims } from "../src/nw.ts";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";

test("nw shims provide clipboard text, process stdio and EventEmitter helpers", () => {
  const prevWindow = (globalThis as any).window;
  (globalThis as any).window = { innerWidth: 640, innerHeight: 480 };
  try {
    const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
    const fs = createFS(vfs, () => {});
    const { nw, process, require } = installShims(
      { game: { name: "G" }, virtual: { root: "/rpg", webroot: "/rpg/www" } },
      fs,
      { quit() {}, warn() {} }
    );
    const clip = nw.Clipboard.get();
    clip.setText("hello");
    assert.equal(clip.getText(), "hello");
    clip.clear();
    assert.equal(clip.getText(), "");

    const logs: string[] = [];
    const oldLog = console.log;
    console.log = ((msg: any) => logs.push(String(msg))) as any;
    try {
      process.stdout.write("line\n");
    } finally {
      console.log = oldLog;
    }
    assert.deepEqual(logs, ["line"]);

    const EE = require("events").EventEmitter;
    const ee = new EE();
    const order: string[] = [];
    ee.on("x", () => order.push("last"));
    ee.prependListener("x", () => order.push("first"));
    assert.equal(ee.listenerCount("x"), 2);
    ee.emit("x");
    assert.deepEqual(order, ["first", "last"]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});
