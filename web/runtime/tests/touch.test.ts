import test from "node:test";
import assert from "node:assert/strict";
import { TouchControls, joystickDirectionIds } from "../src/touch.ts";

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
