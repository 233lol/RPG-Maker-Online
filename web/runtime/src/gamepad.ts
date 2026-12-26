import { dispatchKey } from "./input";
import { DEFAULT_KEYS, DEFAULT_GAMEPAD_KEYS, type GamepadAction, type GamepadDeadzone, type TouchButtonId } from "./prefs";

export function deadzoneFor(level: GamepadDeadzone | undefined): number {
  if (level === "low") return 0.25;
  if (level === "high") return 0.65;
  return 0.45;
}

// Native Gamepad API bridge: polls connected controllers and translates the
// standard mapping into the same synthetic key events used by RPG Maker Input.

export const GAMEPAD_BUTTONS: Record<number, GamepadAction> = {
  0: "a", // A -> confirm
  1: "b", // B -> cancel
  2: "fast", // X -> fast
  3: "back", // Y -> back
  4: "shoulderL", // LB
  5: "shoulderR", // RB
  6: "triggerL", // LT
  7: "triggerR", // RT
  8: "back", // Back/Select
  9: "menu", // Start -> menu
  10: "stickL", // L3
  11: "stickR", // R3
  12: "up", // D-pad up
  13: "down", // D-pad down
  14: "left", // D-pad left
  15: "right", // D-pad right
};

const GAMEPAD_BUTTON_LIST: ReadonlyArray<[number, GamepadAction]> = Object.entries(GAMEPAD_BUTTONS).map(([index, action]) => [
  Number(index),
  action,
]);

const GAMEPAD_ACTIVE_POLL_MS = 50;
const GAMEPAD_IDLE_POLL_MS = 1000;

export function gamepadKeyMap(
  keys?: Partial<Record<TouchButtonId, number>>,
  gamepadKeys?: Partial<Record<GamepadAction, number>>
): Record<GamepadAction, number> {
  const touch: Record<TouchButtonId, number> = { ...DEFAULT_KEYS };
  if (keys) {
    for (const id of Object.keys(DEFAULT_KEYS) as TouchButtonId[]) {
      const v = Number(keys[id]);
      if (Number.isInteger(v) && v > 0 && v < 256) touch[id] = v;
    }
  }
  const out = {} as Record<GamepadAction, number>;
  for (const id of Object.keys(DEFAULT_GAMEPAD_KEYS) as GamepadAction[]) {
    if (id in touch) out[id] = touch[id as unknown as TouchButtonId];
    else out[id] = DEFAULT_GAMEPAD_KEYS[id];
  }
  if (gamepadKeys) {
    for (const id of Object.keys(DEFAULT_GAMEPAD_KEYS) as GamepadAction[]) {
      const v = Number(gamepadKeys[id]);
      if (Number.isInteger(v) && v > 0 && v < 256) out[id] = v;
    }
  }
  return out;
}

export interface GamepadStatusEntry {
  index: number;
  id: string;
  mapping: string;
  battery: number | null;
  charging: boolean | null;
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
  private keys: Record<GamepadAction, number> = gamepadKeyMap();
  private deadzone = 0.45;
  private vibration = true;
  private lastVibrationAt = 0;
  private activePads: Gamepad[] = [];
  private connectedIds: string[] = [];
  private connectedStatus: GamepadStatusEntry[] = [];
  onGamepadChange?: (count: number, status: GamepadStatusEntry[]) => void;

  setDeadzone(level?: GamepadDeadzone) {
    this.deadzone = deadzoneFor(level);
  }

  setVibration(enabled: boolean) {
    this.vibration = enabled;
  }

  setKeyMap(keys?: Partial<Record<TouchButtonId, number>>, gamepadKeys?: Partial<Record<GamepadAction, number>>) {
    const next = gamepadKeyMap(keys, gamepadKeys);
    const changed = (Object.keys(next) as GamepadAction[]).some((id) => next[id] !== this.keys[id]);
    this.keys = next;
    if (changed && this.enabled) {
      // Release keys that were pressed under the previous mapping before
      // applying the new key codes on the next poll.
      this.releaseAll();
    }
  }

  getStatus() {
    return {
      enabled: this.enabled,
      connected: this.connectedStatus.slice(),
    };
  }

  setEnabled(enabled: boolean) {
    if (this.enabled === enabled) return;
    this.enabled = enabled;
    if (enabled) {
      this.scheduleNext(GAMEPAD_ACTIVE_POLL_MS);
      window.addEventListener("blur", this.releaseAll);
      window.addEventListener("gamepadconnected", this.onGamepadConnected);
      window.addEventListener("gamepaddisconnected", this.onGamepadDisconnected);
      document.addEventListener("visibilitychange", this.onVisibility);
    } else {
      this.scheduleNext(null);
      window.removeEventListener("blur", this.releaseAll);
      window.removeEventListener("gamepadconnected", this.onGamepadConnected);
      window.removeEventListener("gamepaddisconnected", this.onGamepadDisconnected);
      document.removeEventListener("visibilitychange", this.onVisibility);
      this.releaseAll();
      if (this.connectedIds.length) {
        this.connectedIds = [];
        this.connectedStatus = [];
        try {
          this.onGamepadChange?.(0, []);
        } catch {
          /* ignore */
        }
      }
    }
  }

  private stopTimer() {
    if (this.timer !== null) {
      try {
        window.clearTimeout(this.timer);
      } catch {
        /* ignore */
      }
      this.timer = null;
    }
  }

  private scheduleNext(delay: number | null) {
    this.stopTimer();
    if (delay === null || !this.enabled) return;
    this.timer = window.setTimeout(() => {
      this.timer = null;
      if (!this.enabled) return;
      let active = false;
      try {
        if (typeof document === "undefined" || !document.hidden) active = this.poll();
      } catch {
        active = false;
      }
      this.scheduleNext(active ? GAMEPAD_ACTIVE_POLL_MS : GAMEPAD_IDLE_POLL_MS);
    }, delay);
  }

  private onGamepadConnected = () => {
    if (this.enabled) this.scheduleNext(0);
  };

  private onGamepadDisconnected = () => {
    if (this.enabled) this.scheduleNext(0);
  };

  private onVisibility = () => {
    if (document.hidden) {
      this.releaseAll();
      if (this.enabled) this.scheduleNext(GAMEPAD_IDLE_POLL_MS);
    } else if (this.enabled) {
      this.scheduleNext(0);
    }
  };

  /** Returns true when at least one gamepad is connected (poll faster). */
  private poll(): boolean {
    if (!this.enabled) return false;
    let pads: (Gamepad | null)[];
    try {
      pads = navigator.getGamepads ? Array.from(navigator.getGamepads()) : [];
    } catch {
      return false;
    }
    let anyConnected = false;
    for (const pad of pads) {
      if (pad && pad.connected) {
        anyConnected = true;
        break;
      }
    }
    if (!anyConnected && this.connectedIds.length === 0 && this.pressed.size === 0 && this.activePads.length === 0) {
      // Idle path: no pads, no held keys, no stale status to report.
      return false;
    }
    const nowDown = new Set<number>();
    const seen = new Set<string>();
    const statusList: GamepadStatusEntry[] = [];
    const connectedIds: string[] = [];
    for (let idx = 0; idx < pads.length; idx++) {
      const pad = pads[idx];
      if (!pad || !pad.connected) continue;
      const id = `${idx}:${pad.index}`;
      seen.add(id);
      connectedIds.push(id + ":" + String(pad.id || ""));
      const battery: any = (pad as any).battery;
      statusList.push({
        index: pad.index,
        id: String(pad.id || ""),
        mapping: String((pad as any).mapping || ""),
        battery: battery && typeof battery.level === "number" ? battery.level : null,
        charging: battery && typeof battery.charging === "boolean" ? battery.charging : null,
      });
      // Buttons (standard mapping; fallback to direct indices).
      for (const [buttonIndex, action] of GAMEPAD_BUTTON_LIST) {
        if (pad.buttons[buttonIndex] && pad.buttons[buttonIndex].pressed) nowDown.add(this.keys[action]);
      }
      // Analog sticks: left stick for navigation; triggers on either buttons
      // or legacy axes 4/5.
      const states: StickState = { left: false, right: false, up: false, down: false };
      const applyAxis = (x: number, y: number) => {
        const dead = this.deadzone;
        if (x <= -dead) states.left = true;
        if (x >= dead) states.right = true;
        if (y <= -dead) states.up = true;
        if (y >= dead) states.down = true;
      };
      applyAxis(pad.axes[0] || 0, pad.axes[1] || 0);
      const rightStates: StickState = { left: false, right: false, up: false, down: false };
      const applyAxisTo = (target: StickState, x: number, y: number) => {
        const dead = this.deadzone;
        if (x <= -dead) target.left = true;
        if (x >= dead) target.right = true;
        if (y <= -dead) target.up = true;
        if (y >= dead) target.down = true;
      };
      applyAxisTo(rightStates, pad.axes[2] || 0, pad.axes[3] || 0);
      if (states.left || rightStates.left) nowDown.add(this.keys.left);
      if (states.right || rightStates.right) nowDown.add(this.keys.right);
      if (states.up || rightStates.up) nowDown.add(this.keys.up);
      if (states.down || rightStates.down) nowDown.add(this.keys.down);
      const trigL = Math.max(Number(pad.buttons[6]?.value) || 0, Number(pad.axes[4]) || 0);
      const trigR = Math.max(Number(pad.buttons[7]?.value) || 0, Number(pad.axes[5]) || 0);
      if (trigL > 0.5) nowDown.add(this.keys.triggerL);
      if (trigR > 0.5) nowDown.add(this.keys.triggerR);
      this.sticks[id] = states;
    }
    const connectedKey = connectedIds.join("|");
    if (connectedKey !== this.connectedIds.join("|")) {
      this.connectedIds = connectedIds;
      this.connectedStatus = statusList;
      try {
        this.onGamepadChange?.(statusList.length, statusList.slice());
      } catch {
        /* ignore listener errors */
      }
    } else {
      this.connectedStatus = statusList;
    }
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
    let newlyPressed = false;
    for (const code of nowDown) {
      if (!this.pressed.has(code)) {
        this.pressed.add(code);
        newlyPressed = true;
        dispatchKey("keydown", code);
      }
    }
    this.activePads = pads.filter((p): p is Gamepad => !!p && p.connected);
    if (newlyPressed) this.vibrate();
    return anyConnected;
  }

  private vibrate() {
    if (!this.vibration) return;
    const now = Date.now();
    if (now - this.lastVibrationAt < 80) return;
    this.lastVibrationAt = now;
    for (const pad of this.activePads) {
      const actuator: any = (pad as any).vibrationActuator;
      if (actuator && typeof actuator.playEffect === "function") {
        try {
          void actuator
            .playEffect("dual-rumble", {
              startDelay: 0,
              duration: 40,
              weakMagnitude: 0.12,
              strongMagnitude: 0.25,
            })
            ?.catch?.(() => {});
        } catch {
          /* vibration not supported */
        }
        return;
      }
    }
  }

  private releaseAll = () => {
    for (const code of Array.from(this.pressed)) {
      this.pressed.delete(code);
      dispatchKey("keyup", code);
    }
    this.sticks = {};
    this.activePads = [];
  };
}
