import test from "node:test";
import assert from "node:assert/strict";
import { installAudioUnlock } from "../src/audio_unlock.ts";

function makeEnv() {
  const listeners = new Map<string, { fn: (e?: any) => void; capture: boolean }[]>();
  const doc = {
    listeners,
    addEventListener(type: string, fn: (e?: any) => void, opts?: any) {
      const list = listeners.get(type) || [];
      list.push({ fn, capture: typeof opts === "boolean" ? opts : !!opts?.capture });
      listeners.set(type, list);
    },
    fire(type: string, event: any = {}) {
      for (const entry of listeners.get(type) || []) entry.fn({ type, ...event });
    },
  };
  const timeouts: Array<() => void> = [];
  const intervals: Array<() => void> = [];
  const clearedTimers: any[] = [];
  let nextTimerId = 1;
  const win: any = {
    setTimeout: (fn: () => void) => {
      timeouts.push(fn);
      return nextTimerId++;
    },
    clearTimeout: (id: any) => clearedTimers.push(id),
    setInterval: (fn: () => void) => {
      intervals.push(fn);
      return nextTimerId++;
    },
    clearInterval: (id: any) => clearedTimers.push(id),
  };
  const hint = {
    shows: 0,
    hides: 0,
    showAudioHint() {
      this.shows++;
    },
    hideAudioHint() {
      this.hides++;
    },
  };
  const flush = async () => {
    await Promise.resolve();
    await Promise.resolve();
  };
  return { doc, win, timeouts, intervals, clearedTimers, hint, flush };
}

test("audio unlock listens to touch activation events in capture phase", () => {
  const { doc, win, hint } = makeEnv();
  let resumeCalls = 0;
  class FakeAudioContext {
    state = "suspended";
    resume() {
      resumeCalls++;
      this.state = "running";
      return Promise.resolve();
    }
  }
  win.AudioContext = FakeAudioContext;
  const handle = installAudioUnlock(win, doc, () => hint);
  const ctx = new win.AudioContext();
  assert.equal(handle.contexts.length, 1);

  // Touch activation happens on pointerup/touchend, not pointerdown/touchstart.
  doc.fire("pointerdown", { pointerType: "touch" });
  assert.equal(resumeCalls, 0, "touch pointerdown must not consume the activation");
  doc.fire("touchend");
  assert.equal(resumeCalls, 1);
  assert.equal((ctx as any).state, "running");
  assert.equal(handle.isLocked(), false);
  assert.equal(doc.listeners.has("touchstart"), false);

  for (const type of ["pointerdown", "pointerup", "mousedown", "touchend", "click", "keydown"]) {
    const entries = doc.listeners.get(type) || [];
    assert.ok(entries.length > 0, `${type} listener registered`);
    assert.ok(
      entries.every((e) => e.capture),
      `${type} listener must run in capture phase before shadow host stopPropagation`
    );
  }

  // Mouse activation happens on pointerdown.
  resumeCalls = 0;
  (ctx as any).state = "suspended";
  doc.fire("pointerdown", { pointerType: "mouse" });
  assert.equal(resumeCalls, 1);
});

test("audio unlock keeps retrying on later gestures and newly created contexts", () => {
  const { doc, win, hint } = makeEnv();
  let resumeCalls = 0;
  class FakeAudioContext {
    state = "suspended";
    resume() {
      resumeCalls++;
      if (resumeCalls >= 2) this.state = "running";
      return Promise.resolve();
    }
  }
  win.AudioContext = FakeAudioContext;
  const handle = installAudioUnlock(win, doc, () => hint);
  const first = new win.AudioContext();

  doc.fire("touchend");
  assert.equal(resumeCalls, 1);
  assert.equal(handle.isLocked(), true, "still suspended");

  // A later gesture retries instead of being ignored by a one-shot flag.
  doc.fire("touchend");
  assert.equal(resumeCalls, 2);
  assert.equal((first as any).state, "running");

  // Contexts created lazily after activation are also attempted.
  const second = new win.AudioContext();
  assert.ok(handle.contexts.includes(second));
  assert.equal(resumeCalls, 3);
  assert.equal((second as any).state, "running");
});

test("audio unlock drops closed AudioContexts instead of leaking them", () => {
  const { doc, win, hint } = makeEnv();
  class FakeAudioContext {
    state = "suspended";
    listeners = new Set<Function>();
    addEventListener(type: string, fn: Function) {
      if (type === "statechange") this.listeners.add(fn);
    }
    removeEventListener(type: string, fn: Function) {
      if (type === "statechange") this.listeners.delete(fn);
    }
    close() {
      this.state = "closed";
      for (const fn of this.listeners) fn();
    }
    resume() {
      this.state = "running";
      return Promise.resolve();
    }
  }
  win.AudioContext = FakeAudioContext;
  const handle = installAudioUnlock(win, doc, () => hint);
  const first = new win.AudioContext();
  const second = new win.AudioContext();
  assert.equal(handle.contexts.length, 2);
  first.close();
  assert.equal(handle.contexts.length, 1, "closed context removed on statechange");
  assert.equal(handle.contexts[0], second);
  // A context that closed without emitting statechange is pruned lazily.
  second.state = "closed";
  assert.equal(handle.isLocked(), false);
  assert.equal(handle.contexts.length, 0);
  doc.fire("touchend");
  assert.equal(handle.contexts.length, 0);
});

test("audio unlock stops polling hints once a gesture has unlocked audio", () => {
  const { doc, win, timeouts, intervals, clearedTimers, hint } = makeEnv();
  class FakeAudioContext {
    state = "suspended";
    resume() {
      this.state = "running";
      return Promise.resolve();
    }
  }
  win.AudioContext = FakeAudioContext;
  const handle = installAudioUnlock(win, doc, () => hint);
  new win.AudioContext();
  intervals[0]();
  assert.equal(hint.shows, 1);
  doc.fire("pointerdown", { pointerType: "mouse" });
  assert.equal(handle.isLocked(), false);
  timeouts[timeouts.length - 1]();
  assert.equal(hint.hides, 1);
  assert.ok(clearedTimers.length > 0, "hint polling timers are cleared after unlock");
});

test("audio unlock skips resume work and timers on gestures once unlocked", () => {
  const { doc, win, timeouts, hint } = makeEnv();
  let resumeCalls = 0;
  class FakeAudioContext {
    state = "suspended";
    resume() {
      resumeCalls++;
      this.state = "running";
      return Promise.resolve();
    }
  }
  win.AudioContext = FakeAudioContext;
  const handle = installAudioUnlock(win, doc, () => hint);
  new win.AudioContext();
  doc.fire("pointerdown", { pointerType: "mouse" });
  assert.equal(resumeCalls, 1);
  assert.equal(handle.isLocked(), false);
  timeouts[timeouts.length - 1]();
  const timeoutCount = timeouts.length;
  doc.fire("click");
  doc.fire("keydown");
  assert.equal(resumeCalls, 1);
  assert.equal(timeouts.length, timeoutCount, "no extra recheck timer after audio is running");
});

test("blocked HTMLMediaElement.play is retried after a gesture and hint tracks state", async () => {
  const { doc, win, timeouts, intervals, hint, flush } = makeEnv();
  class FakeMedia {
    calls = 0;
    play() {
      this.calls++;
      if (this.calls === 1) {
        const err: any = new Error("play() failed because the user didn't interact");
        err.name = "NotAllowedError";
        return Promise.reject(err);
      }
      return Promise.resolve();
    }
  }
  win.HTMLMediaElement = FakeMedia;
  const handle = installAudioUnlock(win, doc, () => hint);

  const el = new win.HTMLMediaElement();
  const pending = el.play();
  await pending.catch(() => {});
  await flush();
  assert.equal(el.calls, 1);
  assert.ok(handle.pendingMedia.includes(el));
  assert.equal(handle.isLocked(), true);

  // Periodic check shows the hint while audio is blocked.
  intervals[0]();
  assert.equal(hint.shows, 1);

  // Next gesture retries pending media and hides the hint once it succeeds.
  doc.fire("touchend");
  await flush();
  assert.equal(el.calls, 2);
  assert.equal(handle.pendingMedia.length, 0);
  assert.equal(handle.isLocked(), false);
  timeouts[timeouts.length - 1]();
  assert.equal(hint.hides, 1);
});

test("audio unlock ignores untrusted gestures and avoids duplicate hint calls", async () => {
  const { doc, win, intervals, hint } = makeEnv();
  let resumeCalls = 0;
  class FakeAudioContext {
    state = "suspended";
    resume() {
      resumeCalls++;
      this.state = "running";
      return Promise.resolve();
    }
  }
  win.AudioContext = FakeAudioContext;
  installAudioUnlock(win, doc, () => hint);
  new win.AudioContext();
  doc.fire("pointerdown", { pointerType: "mouse", isTrusted: false });
  assert.equal(resumeCalls, 0);
  intervals[0]();
  intervals[0]();
  assert.equal(hint.shows, 1);
});
