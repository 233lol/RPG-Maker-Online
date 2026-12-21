import { dispatchKey } from "./input";

// Native Gamepad API bridge: polls connected controllers and translates the
// standard mapping into the same synthetic key events used by RPG Maker Input.

const BUTTON_KEYS: Record<number, number> = {
  0: 90, // A -> confirm (Z)
  1: 88, // B -> cancel (X)
  2: 16, // X -> fast (Shift)
  9: 27, // Start -> menu (Esc)
  12: 38, // D-pad up
  13: 40, // D-pad down
  14: 37, // D-pad left
  15: 39, // D-pad right
};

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
      for (const [idxStr, code] of Object.entries(BUTTON_KEYS)) {
        if (btn(Number(idxStr))) nowDown.add(code);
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
      if (states.left) nowDown.add(37);
      if (states.right) nowDown.add(39);
      if (states.up) nowDown.add(38);
      if (states.down) nowDown.add(40);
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
