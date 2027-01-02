import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { handlePrefsModalKeydown } from "../src/prefs_panel.ts";

function focusable(name: string, hiddenAncestor = false) {
  let focused = false;
  const el: any = {
    name,
    focus() {
      focused = true;
    },
    get focused() {
      return focused;
    },
    closest(selector: string) {
      return hiddenAncestor && selector === "[hidden]" ? {} : null;
    },
    getAttribute() {
      return null;
    },
  };
  return el;
}

function keyEvent(key: string, shiftKey = false) {
  const ev: any = {
    key,
    shiftKey,
    prevented: false,
    stopped: false,
    preventDefault() {
      this.prevented = true;
    },
    stopPropagation() {
      this.stopped = true;
    },
  };
  return ev;
}

test("prefs modal traps Tab focus and closes on Escape", () => {
  const first = focusable("first");
  const middle = focusable("middle");
  const hidden = focusable("hidden", true);
  const last = focusable("last");
  const outside = focusable("outside");
  const elements = [first, middle, hidden, last];
  let modalFocused = false;
  const modal: any = {
    querySelectorAll() {
      return elements;
    },
    contains(el: any) {
      return elements.includes(el);
    },
    focus() {
      modalFocused = true;
    },
  };

  let closed = 0;
  const esc = keyEvent("Escape");
  handlePrefsModalKeydown(esc, modal, middle, () => closed++);
  assert.equal(esc.prevented, true);
  assert.equal(esc.stopped, true);
  assert.equal(closed, 1);

  // Ignore unrelated keys.
  const other = keyEvent("Enter");
  handlePrefsModalKeydown(other, modal, middle, () => closed++);
  assert.equal(other.prevented, false);
  assert.equal(closed, 1);

  // Tab on the last focusable wraps to the first; hidden elements are skipped.
  const forward = keyEvent("Tab");
  handlePrefsModalKeydown(forward, modal, last, () => closed++);
  assert.equal(forward.prevented, true);
  assert.equal(first.focused, true);

  const backward = keyEvent("Tab", true);
  handlePrefsModalKeydown(backward, modal, first, () => closed++);
  assert.equal(backward.prevented, true);
  assert.equal(last.focused, true);

  // Focus outside the dialog is pulled back inside.
  const escaped = keyEvent("Tab", true);
  handlePrefsModalKeydown(escaped, modal, outside, () => closed++);
  assert.equal(escaped.prevented, true);
  assert.equal(last.focused, true);

  // No focusable controls fall back to focusing the dialog itself.
  const emptyModal: any = {
    querySelectorAll() {
      return [];
    },
    contains() {
      return false;
    },
    focus() {
      modalFocused = true;
    },
  };
  const emptyTab = keyEvent("Tab");
  handlePrefsModalKeydown(emptyTab, emptyModal, null, () => closed++);
  assert.equal(emptyTab.prevented, true);
  assert.equal(modalFocused, true);
});

test("prefs and touch panels declare 44px coarse-pointer targets", () => {
  const dir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../src");
  const prefs = fs.readFileSync(path.join(dir, "prefs_panel_assets.ts"), "utf8");
  assert.match(prefs, /@media \(pointer: coarse\)[\s\S]*?\.gear\s*\{\s*width:\s*44px;\s*height:\s*44px;/);
  assert.match(prefs, /@media \(pointer: coarse\)[\s\S]*?\.modal-close\s*\{\s*width:\s*44px;\s*height:\s*44px;/);
  assert.match(prefs, /@media \(pointer: coarse\)[\s\S]*?\.tab\s*\{[^}]*min-height:\s*44px/);
  // The settings panel shares the overlay shadow root with ui.ts, whose
  // `.modal button` rule would otherwise override tab/close button styles.
  assert.match(prefs, /\.modal \.modal-close\s*\{/);
  assert.match(prefs, /\.modal \.tab\s*\{/);
  assert.match(prefs, /@media \(pointer: coarse\)[\s\S]*?\.quick button\.btn[\s\S]*?min-height:\s*44px/);
  assert.match(prefs, /@media \(pointer: coarse\)[\s\S]*?\.row\s*\{\s*min-height:\s*44px/);
  assert.match(prefs, /@media \(max-width: 480px\)[\s\S]*?\.keys\s*\{\s*grid-template-columns:\s*1fr/);
  assert.match(prefs, /max-height:\s*min\(86dvh,\s*720px\)/);
  const panel = fs.readFileSync(path.join(dir, "prefs_panel.ts"), "utf8");
  assert.match(panel, /private lastTab = "general"/);
  assert.match(panel, /selectTab\(this\.lastTab\)/);
  const touch = fs.readFileSync(path.join(dir, "touch.ts"), "utf8");
  assert.match(touch, /@media \(pointer: coarse\)[\s\S]*?\.rmo-touch-toggle\s*\{\s*min-height:\s*44px/);
  assert.match(touch, /@media \(pointer: coarse\)[\s\S]*?\.rmo-touch \.edit-done\s*\{\s*min-height:\s*44px/);
  assert.match(touch, /@media \(pointer: coarse\)[\s\S]*?\.rmo-touch \.pad \.tbtn[\s\S]*?min-height:\s*44px/);
  assert.match(touch, /@media \(max-width: 640px\)[\s\S]*?\.rmo-touch-toggle[\s\S]*?top:\s*calc\(8px/);
});

test("prefs panel exposes the fast button mode setting", () => {
  const dir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../src");
  const panel = fs.readFileSync(path.join(dir, "prefs_panel.ts"), "utf8");
  assert.match(panel, /data-field="touchFastMode"/);
  assert.match(panel, /Fast button mode/);
  assert.match(panel, /data-field="touchJoystickDeadzone"/);
  assert.match(panel, /data-field="touchJoystickSensitivity"/);
  assert.match(panel, /data-field="touchJoystickCenter"/);
  assert.match(panel, /data-field="touchDpadDiagonal"/);
  assert.match(panel, /data-field="autoFullscreen"/);
  assert.match(panel, /Auto fullscreen on start/);
});

test("runtime UI styles do not leak generic button transforms into shared overlays", () => {
  const dir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../src");
  const ui = fs.readFileSync(path.join(dir, "ui.ts"), "utf8");
  // Shared shadow-root CSS used to have a bare `button:active { transform:
  // translateY(1px) }`, which overrode `.rmo-touch-toggle`'s translateX(-50%)
  // and made the gamepad button jump right / miss half its taps.
  assert.doesNotMatch(ui, /^\s*button(?=[\s:{,.])/m, "generic button selectors must stay scoped");
  assert.match(ui, /\.rmo-fs-btn\s*\{/);
  assert.match(ui, /\.rmo-fs-btn\.hidden\s*\{\s*display:\s*none/);
  assert.match(ui, /:host\(\[data-touch="1"\]\)\s*\.rmo-fs-btn/);
});
