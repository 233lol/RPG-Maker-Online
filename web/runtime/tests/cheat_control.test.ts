import test from "node:test";
import assert from "node:assert/strict";
import {
  installCheatInputGuard,
  isCheatMenuAvailable,
  isCheatMenuOpen,
  isCheatMenuReady,
  openCheatMenu,
  toggleCheatMenu,
} from "../src/cheat_control.ts";

test("cheat menu shortcut is only dispatched when the plugin applied", () => {
  const events: any[] = [];
  const win = {
    __CHEAT_APPLIED__: false,
    dispatchEvent(ev: any) {
      events.push(ev);
      return true;
    },
  };
  assert.equal(isCheatMenuAvailable(win), false);
  assert.equal(openCheatMenu(win), false);
  assert.equal(events.length, 0);
  assert.equal(openCheatMenu(null), false);
});

test("openCheatMenu dispatches a Ctrl+C keydown/keyup pair", () => {
  const events: any[] = [];
  const body = {
    dispatchEvent(ev: any) {
      events.push(ev);
      return true;
    },
  };
  const win = {
    __CHEAT_APPLIED__: true,
    document: { body },
    dispatchEvent(ev: any) {
      events.push(ev);
      return true;
    },
  };
  assert.equal(isCheatMenuAvailable(win), true);
  assert.equal(openCheatMenu(win), true);
  assert.deepEqual(
    events.map((e) => [e.type, e.key, e.code, e.ctrlKey, e.keyCode]),
    [
      ["keydown", "c", "KeyC", true, 67],
      ["keyup", "c", "KeyC", true, 67],
    ]
  );
});

test("openCheatMenu calls the mounted Vue cheat controller directly", () => {
  const opened: string[] = [];
  const controller = { openCheatModal: () => opened.push("open") };
  const mainVNode = { component: { proxy: controller, subTree: null } };
  const vmainVNode = { component: { proxy: {}, subTree: mainVNode } };
  const rootVNode = { component: { proxy: {}, subTree: vmainVNode } };
  const win = {
    __CHEAT_APPLIED__: true,
    document: {
      getElementById(id: string) {
        return id === "app" ? { __vue_app__: { _container: { _vnode: rootVNode } } } : null;
      },
      body: {
        dispatchEvent() {
          throw new Error("keyboard fallback should not run");
        },
      },
    },
    dispatchEvent() {
      throw new Error("keyboard fallback should not run");
    },
  };
  assert.equal(isCheatMenuReady(win), true);
  assert.equal(openCheatMenu(win), true);
  assert.deepEqual(opened, ["open"]);
});

test("toggleCheatMenu opens and closes through the controller", () => {
  let open = false;
  const calls: string[] = [];
  const controller = {
    openCheatModal: () => {
      open = true;
      calls.push("open");
    },
    closeCheatModal: () => {
      open = false;
      calls.push("close");
    },
    toggleCheatModal: () => {
      open = !open;
      calls.push("toggle");
    },
  };
  const vnode = { component: { proxy: controller, subTree: null } };
  const win = {
    __CHEAT_APPLIED__: true,
    document: {
      getElementById(id: string) {
        return id === "app" ? { __vue_app__: { _container: { _vnode: vnode } } } : null;
      },
      querySelector(selector: string) {
        return selector.includes(".cheat-window") && open ? {} : null;
      },
    },
  };
  assert.equal(isCheatMenuOpen(win), false);
  assert.equal(toggleCheatMenu(win), true);
  assert.equal(isCheatMenuOpen(win), true);
  assert.equal(toggleCheatMenu(win), true);
  assert.equal(isCheatMenuOpen(win), false);
  assert.deepEqual(calls, ["open", "close"]);
});

test("installCheatInputGuard stops game-bound input events at the cheat root", () => {
  const listeners = new Map<string, (ev: any) => void>();
  const app = {
    addEventListener(type: string, fn: (ev: any) => void) {
      listeners.set(type, fn);
    },
  };
  assert.equal(installCheatInputGuard(app), true);
  assert.equal(installCheatInputGuard(app), true);
  for (const type of ["touchstart", "pointerdown", "mousedown", "click", "wheel"]) {
    assert.ok(listeners.has(type), `guard installed for ${type}`);
  }
  // Touch move/end must keep bubbling so Vuetify sliders and tooltips work.
  assert.equal(listeners.has("touchmove"), false);
  assert.equal(listeners.has("touchend"), false);
  let stopped = 0;
  listeners.get("touchstart")!({ stopPropagation: () => stopped++ });
  assert.equal(stopped, 1);
  assert.equal(installCheatInputGuard(null), false);
});

test("openCheatMenu fixes keyCode on browser KeyboardEvent objects", () => {
  const events: any[] = [];
  class FakeKeyboardEvent {
    type: string;
    key: string;
    code: string;
    ctrlKey: boolean;
    keyCode = 0;
    which = 0;
    constructor(type: string, init: any) {
      this.type = type;
      this.key = init.key;
      this.code = init.code;
      this.ctrlKey = !!init.ctrlKey;
    }
  }
  const win = {
    __CHEAT_APPLIED__: true,
    KeyboardEvent: FakeKeyboardEvent,
    dispatchEvent(ev: any) {
      events.push(ev);
      return true;
    },
  };
  assert.equal(openCheatMenu(win), true);
  assert.equal(events.length, 2);
  for (const ev of events) {
    assert.equal(ev.keyCode, 67);
    assert.equal(ev.which, 67);
    assert.equal(ev.ctrlKey, true);
  }
});

test("cheat input guard stops keyboard events from editable fields", () => {
  const listeners = new Map<string, (ev: any) => void>();
  const app = {
    addEventListener(type: string, fn: (ev: any) => void) {
      listeners.set(type, fn);
    },
  };
  assert.equal(installCheatInputGuard(app), true);
  assert.ok(listeners.has("keydown"));
  let stopped = 0;
  listeners.get("keydown")!({ target: { tagName: "INPUT" }, stopPropagation: () => stopped++ });
  listeners.get("keydown")!({ target: { tagName: "DIV" }, stopPropagation: () => stopped++ });
  assert.equal(stopped, 1);
});
