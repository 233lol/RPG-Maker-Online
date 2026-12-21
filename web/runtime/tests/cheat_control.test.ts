import test from "node:test";
import assert from "node:assert/strict";
import { isCheatMenuAvailable, openCheatMenu } from "../src/cheat_control.ts";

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
