import { dispatchKey } from "./input";
import { DEFAULT_KEYS, type TouchButtonId } from "./prefs";

// Native Gamepad API bridge: polls connected controllers and translates the
// standard mapping into the same synthetic key events used by RPG Maker Input.

export const GAMEPAD_BUTTONS: Record<number, TouchButtonId> = {
  0: "a", // A -> confirm
  1: "b", // B -> cancel
  2: "fast", // X -> fast
  9: "menu", // Start -> menu
  12: "up", // D-pad up
  13: "down", // D-pad down
  14: "left", // D-pad left
  15: "right", // D-pad right
};

export function gamepadKeyMap(keys?: Partial<Record<TouchButtonId, number>>): Record<TouchButtonId, number> {
  const out = { ...DEFAULT_KEYS };
  if (keys) {
    for (const id of Object.keys(DEFAULT_KEYS) as TouchButtonId[]) {
      const v = Number(keys[id]);
      if (Number.isInteger(v) && v > 0 && v < 256) out[id] = v;
    }
  }
  return out;
}

interface StickState {
  left: boolean;
  right: boolean;
  up: boolean;
  down: boolean;
}

export class GamepadController {
  private enabled = false;
  private timer: number | null = null;
  private pressed = new Set<number>();
  private sticks: Record<string, StickState> = {};
  private keys: Record<TouchButtonId, number> = gamepadKeyMap();

  setKeyMap(keys?: Partial<Record<TouchButtonId, number>>) {
    const next = gamepadKeyMap(keys);
    const changed = (Object.keys(next) as TouchButtonId[]).some((id) => next[id] !== this.keys[id]);
    this.keys = next;
    if (changed && this.enabled) {
      // Release keys that were pressed under the previous mapping before
      // applying the new key codes on the next poll.
      this.releaseAll();
    }
  }

  setEnabled(enabled: boolean) {
    if (this.enabled === enabled) return;
    this.enabled = enabled;
    if (enabled) {
      this.timer = window.setInterval(() => this.poll(), 50);
      window.addEventListener("blur", this.releaseAll);
      document.addEventListener("visibilitychange", this.onVisibility);
    } else {
      if (this.timer !== null) window.clearInterval(this.timer);
      this.timer = null;
      window.removeEventListener("blur", this.releaseAll);
      document.removeEventListener("visibilitychange", this.onVisibility);
      this.releaseAll();
    }
  }

  private onVisibility = () => {
    if (document.hidden) this.releaseAll();
  };

  private poll() {
    if (!this.enabled) return;
    let pads: (Gamepad | null)[] = [];
    try {
      pads = navigator.getGamepads ? Array.from(navigator.getGamepads()) : [];
    } catch {
      return;
    }
    const nowDown = new Set<number>();
    const seen = new Set<string>();
    pads.forEach((pad, idx) => {
      if (!pad || !pad.connected) return;
      const id = `${idx}:${pad.index}`;
      seen.add(id);
      // Buttons (standard mapping; fallback to direct indices).
      const btn = (i: number) => !!(pad.buttons[i] && pad.buttons[i].pressed);
      for (const [idxStr, action] of Object.entries(GAMEPAD_BUTTONS)) {
        if (btn(Number(idxStr))) nowDown.add(this.keys[action]);
      }
      // Analog sticks: left stick and (optionally) right stick for navigation.
      const states: StickState = { left: false, right: false, up: false, down: false };
      const applyAxis = (x: number, y: number) => {
        const dead = 0.45;
        if (x <= -dead) states.left = true;
        if (x >= dead) states.right = true;
        if (y <= -dead) states.up = true;
        if (y >= dead) states.down = true;
      };
      applyAxis(pad.axes[0] || 0, pad.axes[1] || 0);
      if (states.left) nowDown.add(this.keys.left);
      if (states.right) nowDown.add(this.keys.right);
      if (states.up) nowDown.add(this.keys.up);
      if (states.down) nowDown.add(this.keys.down);
      this.sticks[id] = states;
    });
    for (const id of Object.keys(this.sticks)) {
      if (!seen.has(id)) delete this.sticks[id];
    }
    // Key state transitions.
    for (const code of Array.from(this.pressed)) {
      if (!nowDown.has(code)) {
        this.pressed.delete(code);
        dispatchKey("keyup", code);
      }
    }
    for (const code of nowDown) {
      if (!this.pressed.has(code)) {
        this.pressed.add(code);
        dispatchKey("keydown", code);
      }
    }
  }

  private releaseAll = () => {
    for (const code of Array.from(this.pressed)) {
      this.pressed.delete(code);
      dispatchKey("keyup", code);
    }
    this.sticks = {};
  };
}
