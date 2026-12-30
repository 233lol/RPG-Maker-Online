import test from "node:test";
import assert from "node:assert/strict";
import {
  TouchControls,
  dpadDirectionAt,
  dpadDirectionsAt,
  joystickDeadzoneValue,
  joystickDirectionIds,
  joystickOrigin,
  joystickSensitivityValue,
} from "../src/touch.ts";
import { normalizePrefs } from "../src/prefs.ts";

function makeElement() {
  const classes = new Set<string>();
  const attrs = new Map<string, string>();
  const listeners = new Map<string, Function[]>();
  const children: any[] = [];
  const el: any = {
    tagName: "DIV",
    dataset: {},
    style: {
      setProperty(k: string, v: string) {
        (this as any)[k] = v;
      },
      removeProperty(k: string) {
        delete (this as any)[k];
      },
    },
    textContent: "",
    innerHTML: "",
    classList: {
      add(...names: string[]) {
        for (const n of names) classes.add(n);
      },
      remove(...names: string[]) {
        for (const n of names) classes.delete(n);
      },
      toggle(name: string, force?: boolean) {
        if (force === undefined) {
          if (classes.has(name)) classes.delete(name);
          else classes.add(name);
        } else if (force) classes.add(name);
        else classes.delete(name);
        return classes.has(name);
      },
      contains(name: string) {
        return classes.has(name);
      },
    },
    setAttribute(name: string, value: string) {
      attrs.set(name, String(value));
    },
    getAttribute(name: string) {
      return attrs.has(name) ? attrs.get(name)! : null;
    },
    hasAttribute(name: string) {
      return attrs.has(name);
    },
    addEventListener(type: string, fn: Function) {
      const list = listeners.get(type) || [];
      list.push(fn);
      listeners.set(type, list);
    },
    removeEventListener(type: string, fn: Function) {
      const list = listeners.get(type) || [];
      listeners.set(
        type,
        list.filter((f) => f !== fn)
      );
    },
    appendChild(child: any) {
      children.push(child);
      return child;
    },
    remove() {},
    focus() {},
  };
  Object.defineProperty(el, "className", {
    get() {
      return Array.from(classes).join(" ");
    },
    set(value: string) {
      classes.clear();
      for (const part of String(value).split(/\s+/)) if (part) classes.add(part);
    },
  });
  return el;
}

function makeEnv() {
  const layer = makeElement();
  const subElements = new Map<string, any>();
  layer.querySelector = (selector: string) => {
    if (!subElements.has(selector)) subElements.set(selector, makeElement());
    return subElements.get(selector);
  };
  layer.querySelectorAll = () => [];
  const root: any = {
    children: [] as any[],
    appendChild(el: any) {
      this.children.push(el);
      if (el === layer) this.layer = layer;
      return el;
    },
  };
  const doc = {
    addEventListener() {},
    removeEventListener() {},
    createElement(tag: string) {
      if (String(tag).toLowerCase() === "div") return layer;
      return makeElement();
    },
  };
  const win: any = {
    ontouchstart: null,
    matchMedia(query: string) {
      return {
        matches: query === "(hover: hover)",
      };
    },
    addEventListener() {},
    removeEventListener() {},
  };
  return { layer, root, doc, win };
}

test("touch layout editing stays visible when preferences are off or auto hides controls", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  (globalThis as any).window = env.win;
  (globalThis as any).document = env.doc;
  try {
    const visibilities: boolean[] = [];
    const touch = new TouchControls(env.root, (visible) => visibilities.push(visible));
    // auto + non-coarse device with hover leaves the layer hidden by default.
    assert.equal(touch.isShown, false);
    assert.equal(env.layer.classList.contains("hidden"), true);

    // Entering edit mode forces the controls and Done button visible.
    touch.beginEdit();
    assert.equal(touch.isShown, true);
    assert.equal(touch.isEditing, true);
    assert.equal(env.layer.classList.contains("editing"), true);
    assert.equal(env.layer.classList.contains("hidden"), false);

    // Completing a drag only applies offsets; even a full preference reapply
    // must not hide the editor while edit mode is active.
    touch.applyOffsets({ x: 12, y: -8 }, { x: 4, y: 6 });
    touch.applyPreference("auto");
    assert.equal(touch.isShown, true);
    assert.equal(touch.isEditing, true);
    assert.equal(env.layer.classList.contains("editing"), true);
    touch.applyPreference("off");
    assert.equal(touch.isShown, true);
    assert.equal(env.layer.classList.contains("editing"), true);
    assert.equal(env.layer.classList.contains("hidden"), false);

    // Once editing ends, the preference applies again (off hides controls).
    touch.setEditMode(false);
    assert.equal(touch.isEditing, false);
    assert.equal(touch.isShown, false);
    assert.equal(env.layer.classList.contains("hidden"), true);

    // Preference on shows them normally.
    touch.applyPreference("on");
    assert.equal(touch.isShown, true);
    assert.equal(env.layer.classList.contains("hidden"), false);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("joystickDirectionIds maps stick offsets to four or eight directions with a deadzone", () => {
  assert.deepEqual(joystickDirectionIds(0, 0, 72), []);
  assert.deepEqual(joystickDirectionIds(10, 8, 72), []);
  assert.deepEqual(joystickDirectionIds(0, -72, 72), ["up"]);
  assert.deepEqual(joystickDirectionIds(0, 72, 72), ["down"]);
  assert.deepEqual(joystickDirectionIds(-72, 0, 72), ["left"]);
  assert.deepEqual(joystickDirectionIds(72, 0, 72), ["right"]);
  assert.deepEqual(joystickDirectionIds(50, -50, 72), ["up", "right"]);
  assert.deepEqual(joystickDirectionIds(-50, 50, 72), ["down", "left"]);
  // Near the cardinal axis with a slight diagonal component stays cardinal.
  assert.deepEqual(joystickDirectionIds(70, -12, 72), ["right"]);
});

test("joystick deadzone and sensitivity settings change direction thresholds", () => {
  assert.equal(joystickDeadzoneValue("low"), 0.16);
  assert.equal(joystickDeadzoneValue("medium"), 0.28);
  assert.equal(joystickDeadzoneValue("high"), 0.42);
  assert.equal(joystickSensitivityValue("low"), 0.8);
  assert.equal(joystickSensitivityValue("medium"), 1);
  assert.equal(joystickSensitivityValue("high"), 1.25);
  assert.deepEqual(joystickDirectionIds(12, 0, 72), []);
  assert.deepEqual(joystickDirectionIds(12, 0, 72, joystickDeadzoneValue("low")), ["right"]);
  assert.deepEqual(joystickDirectionIds(17, 0, 72), []);
  assert.deepEqual(joystickDirectionIds(17, 0, 72, 0.28, joystickSensitivityValue("high")), ["right"]);
  assert.deepEqual(joystickDirectionIds(17, 0, 72, 0.28, joystickSensitivityValue("low")), []);
  assert.deepEqual(joystickDirectionIds(30, 0, 72, joystickDeadzoneValue("high")), []);
});

test("dpadDirectionAt picks the dominant cardinal direction with a center deadzone", () => {
  assert.equal(dpadDirectionAt(0, 0, 162), null);
  assert.equal(dpadDirectionAt(10, 8, 162), null);
  assert.equal(dpadDirectionAt(0, -54, 162), "up");
  assert.equal(dpadDirectionAt(0, 54, 162), "down");
  assert.equal(dpadDirectionAt(-54, 0, 162), "left");
  assert.equal(dpadDirectionAt(54, 0, 162), "right");
  assert.equal(dpadDirectionAt(52, -14, 162), "right");
  assert.equal(dpadDirectionAt(-12, 52, 162), "down");
  assert.deepEqual(dpadDirectionsAt(52, -14, 162), ["right"]);
  assert.deepEqual(dpadDirectionsAt(52, -52, 162), ["right"]);
  assert.deepEqual(dpadDirectionsAt(52, -52, 162, true), ["right", "up"]);
  assert.deepEqual(dpadDirectionsAt(-52, 56, 162, true), ["down", "left"]);
  assert.deepEqual(dpadDirectionsAt(0, -54, 162, true), ["up"]);
});

test("joystickOrigin recenters within the pad while staying near the touch point", () => {
  assert.deepEqual(joystickOrigin(100, 100, 100, 100, 72), { x: 100, y: 100 });
  const near = joystickOrigin(112, 104, 100, 100, 72);
  assert.equal(Math.round(near.x), 112);
  assert.equal(Math.round(near.y), 104);
  const edge = joystickOrigin(172, 100, 100, 100, 72);
  assert.ok(edge.x > 110 && edge.x < 130, "touch at edge is clamped near center");
  assert.equal(edge.y, 100);
});

test("touch fast button latches in toggle mode and releases on blur/reset", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  const events: any[] = [];
  const doc = {
    ...env.doc,
    dispatchEvent(ev: any) {
      events.push({ type: ev.type, keyCode: (ev as any).keyCode });
      return true;
    },
  };
  (globalThis as any).window = env.win;
  (globalThis as any).document = doc;
  try {
    const touch = new TouchControls(env.root, () => {});
    const fast = makeElement();
    fast.dataset.btn = "fast";
    fast.dataset.key = "16";
    const originalQS = env.layer.querySelector;
    env.layer.querySelector = (sel: string) => (sel.includes('data-btn="fast"') ? fast : originalQS(sel));
    const pointer = (id: number) => ({ pointerId: id, preventDefault() {}, stopPropagation() {} });
    (touch as any).toggleFast(fast, pointer(1));
    assert.equal(events.filter((e) => e.type === "keydown" && e.keyCode === 16).length, 1);
    assert.equal((touch as any).fastLatched, true);
    assert.equal((touch as any).keyCounts.get(16), 1);
    assert.equal(fast.getAttribute("aria-pressed"), "true");
    // Lifting the finger does not release the latched fast key.
    (touch as any).release(pointer(1));
    assert.equal(events.filter((e) => e.type === "keyup").length, 0);
    // A second tap toggles it off.
    (touch as any).toggleFast(fast, pointer(2));
    assert.equal(events.filter((e) => e.type === "keyup" && e.keyCode === 16).length, 1);
    assert.equal((touch as any).fastLatched, false);
    assert.equal((touch as any).keyCounts.size, 0);
    // Blur/releaseAll clears a latched key.
    (touch as any).toggleFast(fast, pointer(3));
    assert.equal((touch as any).fastLatched, true);
    (touch as any).releaseAll();
    assert.equal((touch as any).fastLatched, false);
    assert.equal(events.filter((e) => e.type === "keyup" && e.keyCode === 16).length, 2);
    // Hold mode behaves like a normal momentary button.
    touch.applyFastMode("hold");
    (touch as any).press(fast, pointer(4));
    assert.equal(events.filter((e) => e.type === "keydown" && e.keyCode === 16).length, 3);
    (touch as any).release(pointer(4));
    assert.equal(events.filter((e) => e.type === "keyup" && e.keyCode === 16).length, 3);
    assert.equal((touch as any).fastLatched, false);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("viewport resize/orientation change releases held and latched keys", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  const winListeners = new Map<string, Function[]>();
  const win: any = {
    ...env.win,
    addEventListener(type: string, fn: Function) {
      winListeners.set(type, [...(winListeners.get(type) || []), fn]);
    },
  };
  const events: any[] = [];
  const doc = {
    ...env.doc,
    dispatchEvent(ev: any) {
      events.push({ type: ev.type, keyCode: (ev as any).keyCode });
      return true;
    },
  };
  (globalThis as any).window = win;
  (globalThis as any).document = doc;
  try {
    const touch = new TouchControls(env.root, () => {});
    const dir = makeElement();
    dir.dataset.btn = "right";
    dir.dataset.key = "39";
    const fast = makeElement();
    fast.dataset.btn = "fast";
    fast.dataset.key = "16";
    const pointer = (id: number) => ({ pointerId: id, preventDefault() {}, stopPropagation() {} });
    (touch as any).press(dir, pointer(1));
    (touch as any).toggleFast(fast, pointer(2));
    assert.equal(events.filter((e) => e.type === "keydown").length, 2);
    for (const listener of winListeners.get("resize") || []) listener({});
    assert.deepEqual(
      events
        .filter((e) => e.type === "keyup" && (e.keyCode === 39 || e.keyCode === 16))
        .map((e) => e.keyCode)
        .sort(),
      [16, 39]
    );
    assert.equal((touch as any).keyCounts.size, 0);
    assert.equal((touch as any).fastLatched, false);

    // Orientation changes hit the same cleanup path.
    (touch as any).press(dir, pointer(3));
    for (const listener of winListeners.get("orientationchange") || []) listener({});
    assert.equal(events.filter((e) => e.type === "keyup" && e.keyCode === 39).length, 2);
    assert.equal((touch as any).keyCounts.size, 0);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("fast button leaves Shift released when the game enables Always Dash", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  env.win.ConfigManager = { alwaysDash: true };
  const events: any[] = [];
  const doc = {
    ...env.doc,
    dispatchEvent(ev: any) {
      events.push({ type: ev.type, keyCode: (ev as any).keyCode });
      return true;
    },
  };
  (globalThis as any).window = env.win;
  (globalThis as any).document = doc;
  try {
    const touch = new TouchControls(env.root, () => {});
    const fast = makeElement();
    fast.dataset.btn = "fast";
    fast.dataset.key = "16";
    const pointer = (id: number) => ({ pointerId: id, preventDefault() {}, stopPropagation() {} });
    (touch as any).toggleFast(fast, pointer(1));
    assert.equal((touch as any).fastLatched, true);
    assert.equal(events.filter((e) => e.type === "keydown").length, 0, "Always Dash does not press Shift");
    (touch as any).release(pointer(1));
    (touch as any).toggleFast(fast, pointer(2));
    assert.equal((touch as any).fastLatched, false);
    assert.equal(events.filter((e) => e.type === "keyup").length, 0, "no unmatched Shift keyup");
    // Hold mode is also a no-op for Shift while Always Dash is on.
    touch.applyFastMode("hold");
    (touch as any).press(fast, pointer(3));
    assert.equal(events.filter((e) => e.type === "keydown").length, 0);
    (touch as any).release(pointer(3));
    assert.equal(events.filter((e) => e.type === "keyup").length, 0);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("extra keys marked toggle latch until tapped again and clear on blur", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  const events: any[] = [];
  const doc = {
    ...env.doc,
    dispatchEvent(ev: any) {
      events.push({ type: ev.type, keyCode: (ev as any).keyCode });
      return true;
    },
  };
  (globalThis as any).window = env.win;
  (globalThis as any).document = doc;
  try {
    const touch = new TouchControls(env.root, () => {});
    const extra = makeElement();
    extra.dataset.btn = "extra_81";
    extra.dataset.key = "81";
    extra.dataset.toggle = "1";
    const pointer = (id: number) => ({ pointerId: id, preventDefault() {}, stopPropagation() {} });
    (touch as any).toggleExtraKey(extra, pointer(1));
    assert.equal(events.filter((e) => e.type === "keydown" && e.keyCode === 81).length, 1);
    assert.equal((touch as any).keyCounts.get(81), 1);
    assert.equal(extra.classList.contains("latched"), true);
    assert.equal(extra.getAttribute("aria-pressed"), "true");
    // Normal pointer release does nothing for a latched extra key.
    (touch as any).release(pointer(1));
    assert.equal(events.filter((e) => e.type === "keyup").length, 0);
    (touch as any).toggleExtraKey(extra, pointer(2));
    assert.equal(events.filter((e) => e.type === "keyup" && e.keyCode === 81).length, 1);
    assert.equal(extra.classList.contains("latched"), false);
    assert.equal(extra.getAttribute("aria-pressed"), "false");
    // Blur/releaseAll clears it like the fast latch.
    (touch as any).toggleExtraKey(extra, pointer(3));
    assert.equal(extra.classList.contains("latched"), true);
    (touch as any).releaseAll();
    assert.equal(events.filter((e) => e.type === "keyup" && e.keyCode === 81).length, 2);
    assert.equal(extra.classList.contains("latched"), false);
    assert.equal(extra.getAttribute("aria-pressed"), "false");
    assert.equal((touch as any).keyCounts.size, 0);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("normalizePrefs validates touchFastMode and extra key toggle flag", () => {
  assert.equal(normalizePrefs({ touchFastMode: "toggle" }).touchFastMode, "toggle");
  assert.equal(normalizePrefs({ touchFastMode: "hold" }).touchFastMode, "hold");
  assert.equal(normalizePrefs({ touchFastMode: "invalid" }).touchFastMode, undefined);
  assert.deepEqual(
    normalizePrefs({
      extraKeys: [
        { code: 81, label: "PU", toggle: true },
        { code: 82, label: "PV", toggle: false },
      ],
    }).extraKeys,
    [
      { code: 81, label: "PU", toggle: true },
      { code: 82, label: "PV" },
    ]
  );
  assert.deepEqual(
    normalizePrefs({
      touchJoystickDeadzone: "high",
      touchJoystickSensitivity: "low",
      touchJoystickCenter: "fixed",
    }),
    { touchJoystickDeadzone: "high", touchJoystickSensitivity: "low", touchJoystickCenter: "fixed" }
  );
  assert.deepEqual(normalizePrefs({ touchJoystickDeadzone: "huge", touchJoystickSensitivity: "max", touchJoystickCenter: "middle" }), {});
  assert.equal(normalizePrefs({ touchDpadDiagonal: true }).touchDpadDiagonal, true);
  assert.equal(normalizePrefs({ touchDpadDiagonal: "yes" }).touchDpadDiagonal, undefined);
});

test("pad mode toggles the joystick class and releases keys when switching back", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  (globalThis as any).window = env.win;
  (globalThis as any).document = env.doc;
  try {
    const touch = new TouchControls(env.root, () => {});
    touch.applyPadMode("joystick");
    assert.equal(env.layer.classList.contains("joystick"), true);
    touch.applyPadMode("buttons");
    assert.equal(env.layer.classList.contains("joystick"), false);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("touch keeps multi-pointer key counts, releases on window pointer end and captures edit Escape", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const env = makeEnv();
  const winListeners = new Map<string, { fn: Function; capture?: boolean }[]>();
  const win: any = {
    ...env.win,
    addEventListener(type: string, fn: Function, opts?: any) {
      winListeners.set(type, [...(winListeners.get(type) || []), { fn, capture: !!(opts && opts.capture) || opts === true }]);
    },
    removeEventListener() {},
  };
  const events: any[] = [];
  const doc = {
    ...env.doc,
    dispatchEvent(ev: any) {
      events.push({ type: ev.type, keyCode: (ev as any).keyCode });
      return true;
    },
  };
  (globalThis as any).window = win;
  (globalThis as any).document = doc;
  try {
    const touch = new TouchControls(env.root, () => {});
    const btn1 = makeElement();
    const btn2 = makeElement();
    btn1.dataset.key = "90";
    btn2.dataset.key = "90";
    let capturesReleased = 0;
    btn1.releasePointerCapture = () => {
      capturesReleased++;
    };
    const pointer = (id: number) => ({
      pointerId: id,
      preventDefault() {},
      stopPropagation() {},
    });
    (touch as any).press(btn1, pointer(1));
    (touch as any).press(btn2, pointer(2));
    assert.equal(events.filter((e) => e.type === "keydown" && e.keyCode === 90).length, 1);
    assert.equal(btn1.classList.contains("pressed"), true);
    (touch as any).release(pointer(1));
    assert.equal(events.filter((e) => e.type === "keyup").length, 0);
    assert.equal(btn1.classList.contains("pressed"), false);
    assert.equal(btn2.classList.contains("pressed"), true);
    assert.equal((touch as any).keyCounts.get(90), 1);
    (touch as any).release(pointer(2));
    assert.equal(events.filter((e) => e.type === "keyup").length, 1);
    assert.equal((touch as any).keyCounts.size, 0);
    assert.equal(capturesReleased, 1);

    // A pointerup delivered only to window releases a button whose capture failed.
    (touch as any).press(btn1, pointer(3));
    const windowUp = (winListeners.get("pointerup") || [])[0];
    assert.ok(windowUp);
    windowUp!.fn(pointer(3));
    assert.equal((touch as any).keyCounts.size, 0);

    // Escape leaving layout editing is captured before game handlers see it.
    touch.beginEdit();
    const keydown = (winListeners.get("keydown") || []).find((l) => l.capture);
    assert.ok(keydown);
    let prevented = false;
    let stopped = false;
    keydown!.fn({
      key: "Escape",
      preventDefault() {
        prevented = true;
      },
      stopPropagation() {
        stopped = true;
      },
    });
    assert.equal(prevented, true);
    assert.equal(stopped, true);
    assert.equal(touch.isEditing, false);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});
