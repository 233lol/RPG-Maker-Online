import test from "node:test";
import assert from "node:assert/strict";
import {
  FullscreenController,
  enterFullscreen,
  exitFullscreen,
  fullscreenSupported,
  isDisplayFullscreen,
  isFullscreen,
} from "../src/fullscreen.ts";

function makeMock(opts: { displayFullscreen?: boolean; rejectRequest?: boolean; webkitOnly?: boolean } = {}) {
  let fullEl: any = null;
  const docListeners = new Map<string, Function[]>();
  const winListeners = new Map<string, Function[]>();
  const emitDoc = (type: string) => {
    for (const fn of docListeners.get(type) || []) fn({ type });
  };
  const root: any = {};
  const doc: any = {
    documentElement: root,
    get fullscreenElement() {
      return fullEl;
    },
    setFullscreen(v: boolean) {
      if (v) {
        fullEl = root;
      } else {
        fullEl = null;
      }
      emitDoc("fullscreenchange");
    },
    addEventListener(type: string, fn: Function) {
      docListeners.set(type, [...(docListeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      docListeners.set(
        type,
        (docListeners.get(type) || []).filter((f) => f !== fn)
      );
    },
    set fullscreenElement(v: any) {
      fullEl = v;
    },
  };
  if (!opts.webkitOnly) {
    root.requestFullscreen = async () => {
      if (opts.rejectRequest) throw new Error("denied");
      doc.setFullscreen(true);
    };
    doc.exitFullscreen = async () => {
      doc.setFullscreen(false);
    };
  } else {
    root.webkitRequestFullscreen = () => {
      fullEl = root;
      emitDoc("webkitfullscreenchange");
    };
    doc.webkitExitFullscreen = () => {
      fullEl = null;
      emitDoc("webkitfullscreenchange");
    };
  }
  const win: any = {
    matchMedia(query: string) {
      return { matches: query === "(display-mode: fullscreen)" && !!opts.displayFullscreen };
    },
    addEventListener(type: string, fn: Function) {
      winListeners.set(type, [...(winListeners.get(type) || []), fn]);
    },
    removeEventListener(type: string, fn: Function) {
      winListeners.set(
        type,
        (winListeners.get(type) || []).filter((f) => f !== fn)
      );
    },
    gesture(type: string, extra: Record<string, any> = {}) {
      for (const fn of (winListeners.get(type) || []).slice()) fn({ type, ...extra });
    },
  };
  return { doc, win, root };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

test("fullscreen helpers support standard and WebKit APIs", async () => {
  const standard = makeMock();
  assert.equal(fullscreenSupported(standard.doc), true);
  assert.equal(isFullscreen(standard.doc), false);
  assert.equal(await enterFullscreen(standard.doc), true);
  assert.equal(isFullscreen(standard.doc), true);
  assert.equal(await exitFullscreen(standard.doc), true);
  assert.equal(isFullscreen(standard.doc), false);

  const webkit = makeMock({ webkitOnly: true });
  assert.equal(fullscreenSupported(webkit.doc), true);
  assert.equal(await enterFullscreen(webkit.doc), true);
  assert.equal(isFullscreen(webkit.doc), true);
  assert.equal(await exitFullscreen(webkit.doc), true);
  assert.equal(isFullscreen(webkit.doc), false);

  const none: any = { documentElement: {} };
  assert.equal(fullscreenSupported(none), false);
  assert.equal(await enterFullscreen(none), false);
  assert.equal(await exitFullscreen(none), true);
  assert.equal(isDisplayFullscreen({ matchMedia: () => ({ matches: true }) }), true);
  assert.equal(isDisplayFullscreen({ matchMedia: () => ({ matches: false }) }), false);
  assert.equal(isDisplayFullscreen(null), false);
});

test("FullscreenController enters automatically and retries on the first user gesture", async () => {
  // Immediate attempt is rejected (as on a fresh page load without a gesture).
  const rejected = makeMock({ rejectRequest: true });
  const ctl = new FullscreenController({ doc: rejected.doc, win: rejected.win });
  ctl.setWanted(true);
  await flush();
  assert.equal(ctl.isFullscreen(), false);
  assert.equal(ctl.wantsFullscreen(), true);

  // Simulate the browser accepting after a gesture: rebuild with a controller
  // whose request is rejected only until the first gesture retry.
  let allow = false;
  const doc2: any = {
    documentElement: {
      requestFullscreen: async () => {
        if (!allow) throw new Error("not allowed");
        doc2.fullscreenElement = doc2.documentElement;
      },
    },
    fullscreenElement: null,
    addEventListener() {},
    removeEventListener() {},
    exitFullscreen: async () => {
      doc2.fullscreenElement = null;
    },
  };
  const ctl2 = new FullscreenController({ doc: doc2, win: rejected.win });
  const states: boolean[] = [];
  ctl2.onStateChange = (full, available) => {
    assert.equal(available, true);
    states.push(full);
  };
  ctl2.setWanted(true);
  await flush();
  assert.equal(ctl2.isFullscreen(), false);
  allow = true;
  rejected.win.gesture("pointerup");
  await flush();
  assert.equal(ctl2.isFullscreen(), true);
  assert.equal(states[states.length - 1], true);

  // Events matching the ignore predicate leave the pending retry armed.
  let allow3 = false;
  const doc3: any = {
    documentElement: {
      requestFullscreen: async () => {
        if (!allow3) throw new Error("not allowed");
        doc3.fullscreenElement = doc3.documentElement;
      },
    },
    fullscreenElement: null,
    addEventListener() {},
    removeEventListener() {},
  };
  const ctl3 = new FullscreenController({
    doc: doc3,
    win: rejected.win,
    ignoreEvent: (ev) => !!ev?.ignored,
  });
  ctl3.setWanted(true);
  await flush();
  allow3 = true;
  rejected.win.gesture("pointerup", { ignored: true });
  await flush();
  assert.equal(ctl3.isFullscreen(), false);
  // Synthetic events (touch/gamepad bridge) must not trigger the gesture retry.
  rejected.win.gesture("keydown", { isTrusted: false });
  await flush();
  assert.equal(ctl3.isFullscreen(), false);
  rejected.win.gesture("pointerup", { isTrusted: true });
  await flush();
  assert.equal(ctl3.isFullscreen(), true);
});

test("FullscreenController remembers Esc exit, toggle changes preference, and ignores navigation exit", async () => {
  const env = makeMock();
  const ctl = new FullscreenController({ doc: env.doc, win: env.win });
  const wants: boolean[] = [];
  ctl.onWantChange = (want) => wants.push(want);
  ctl.setWanted(true);
  await flush();
  assert.equal(ctl.isFullscreen(), true);
  assert.deepEqual(wants, []);

  // Esc/browser exit -> remember off for this game.
  env.doc.setFullscreen(false);
  assert.equal(ctl.wantsFullscreen(), false);
  assert.deepEqual(wants, [false]);

  // Button toggle enters and remembers on, then exits and remembers off.
  assert.equal(await ctl.toggle(), true);
  assert.equal(ctl.isFullscreen(), true);
  assert.equal(ctl.wantsFullscreen(), true);
  assert.deepEqual(wants, [false, true]);
  assert.equal(await ctl.toggle(), true);
  assert.equal(ctl.isFullscreen(), false);
  assert.equal(ctl.wantsFullscreen(), false);
  assert.deepEqual(wants, [false, true, false]);

  // Leaving the page exits fullscreen without overwriting the preference.
  ctl.setWanted(true);
  await flush();
  assert.equal(ctl.isFullscreen(), true);
  ctl.markLeaving();
  env.doc.setFullscreen(false);
  assert.equal(ctl.wantsFullscreen(), true);
  assert.deepEqual(wants, [false, true, false]);
  ctl.destroy();
});

test("FullscreenController hides/disables itself in installed fullscreen display mode", async () => {
  const env = makeMock({ displayFullscreen: true });
  const ctl = new FullscreenController({ doc: env.doc, win: env.win });
  const state: [boolean, boolean][] = [];
  ctl.onStateChange = (full, available) => state.push([full, available]);
  ctl.setWanted(true);
  await flush();
  assert.equal(ctl.available(), false);
  assert.equal(ctl.isFullscreen(), false);
  assert.deepEqual(state[state.length - 1], [false, false]);
  assert.equal(await ctl.toggle(), false);
});
