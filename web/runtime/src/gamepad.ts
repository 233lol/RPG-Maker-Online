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

export type GamepadsProvider = () => ArrayLike<Gamepad | null> | null | undefined;

// RPG Maker MV/MZ poll navigator.getGamepads() natively (Input._pollGamepads).
// The runtime already bridges gamepads to synthetic keyboard events with
// configurable mappings, so leaving the engine's mapper active makes buttons
// such as Xbox B dispatch twice (native "cancel" + synthetic Escape). Claim the
// native getter for the runtime bridge and return an empty list to game code.
export function claimNativeGamepads(nav: any): GamepadsProvider | null {
  if (!nav || typeof nav.getGamepads !== "function") return null;
  const native = nav.getGamepads.bind(nav);
  try {
    Object.defineProperty(nav, "getGamepads", {
      configurable: true,
      writable: true,
      value: () => [],
    });
  } catch {
    try {
      nav.getGamepads = () => [];
    } catch {
      /* ignore read-only navigator */
    }
  }
  return native;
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
  private focused = true;
  private connectedIds: string[] = [];
  private connectedKey = "";
  private connectedStatus: GamepadStatusEntry[] = [];
  private nowDown = new Set<number>();
  private seenIds = new Set<string>();
  private connectedIdsScratch: string[] = [];
  private statusScratch: GamepadStatusEntry[] = [];
  private getGamepadsFn: GamepadsProvider | null = null;
  onGamepadChange?: (count: number, status: GamepadStatusEntry[]) => void;

  constructor(getGamepads?: GamepadsProvider | null) {
    if (getGamepads) {
      this.getGamepadsFn = getGamepads;
    } else if (typeof navigator !== "undefined" && typeof navigator.getGamepads === "function") {
      const nav = navigator;
      this.getGamepadsFn = () => nav.getGamepads();
    }
  }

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
      this.focused = true;
      this.scheduleNext(GAMEPAD_ACTIVE_POLL_MS);
      window.addEventListener("blur", this.onWindowBlur);
      window.addEventListener("focus", this.onWindowFocus);
      window.addEventListener("gamepadconnected", this.onGamepadConnected);
      window.addEventListener("gamepaddisconnected", this.onGamepadDisconnected);
      document.addEventListener("visibilitychange", this.onVisibility);
    } else {
      this.scheduleNext(null);
      window.removeEventListener("blur", this.onWindowBlur);
      window.removeEventListener("focus", this.onWindowFocus);
      window.removeEventListener("gamepadconnected", this.onGamepadConnected);
      window.removeEventListener("gamepaddisconnected", this.onGamepadDisconnected);
      document.removeEventListener("visibilitychange", this.onVisibility);
      this.releaseAll();
      if (this.connectedIds.length || this.connectedKey) {
        this.connectedIds = [];
        this.connectedKey = "";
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

  private onWindowBlur = () => {
    this.focused = false;
    this.releaseAll();
  };

  private onWindowFocus = () => {
    this.focused = true;
    if (this.enabled) this.scheduleNext(0);
  };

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
    if (!this.enabled || !this.focused) return false;
    let pads: (Gamepad | null)[];
    try {
      const list = this.getGamepadsFn ? this.getGamepadsFn() : [];
      pads = list ? Array.from(list) : [];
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
    const nowDown = this.nowDown;
    nowDown.clear();
    const seen = this.seenIds;
    seen.clear();
    const statusList = this.statusScratch;
    statusList.length = 0;
    const connectedIds = this.connectedIdsScratch;
    connectedIds.length = 0;
    this.activePads.length = 0;
    let statusCount = 0;
    for (let idx = 0; idx < pads.length; idx++) {
      const pad = pads[idx];
      if (!pad || !pad.connected) continue;
      const id = `${idx}:${pad.index}`;
      seen.add(id);
      connectedIds.push(id + ":" + String(pad.id || ""));
      this.activePads.push(pad);
      const battery: any = (pad as any).battery;
      const padId = String(pad.id || "");
      const mapping = String((pad as any).mapping || "");
      const batteryLevel = battery && typeof battery.level === "number" ? battery.level : null;
      const charging = battery && typeof battery.charging === "boolean" ? battery.charging : null;
      const prevStatus = this.connectedStatus[statusCount++];
      statusList.push(
        prevStatus &&
          prevStatus.index === pad.index &&
          prevStatus.id === padId &&
          prevStatus.mapping === mapping &&
          prevStatus.battery === batteryLevel &&
          prevStatus.charging === charging
          ? prevStatus
          : { index: pad.index, id: padId, mapping, battery: batteryLevel, charging }
      );
      // Buttons (standard mapping; fallback to direct indices).
      for (const [buttonIndex, action] of GAMEPAD_BUTTON_LIST) {
        if (pad.buttons[buttonIndex] && pad.buttons[buttonIndex].pressed) nowDown.add(this.keys[action]);
      }
      // Analog sticks: both sticks navigate; triggers on either buttons or
      // legacy axes 4/5.
      let states = this.sticks[id];
      if (!states) {
        states = { left: false, right: false, up: false, down: false };
        this.sticks[id] = states;
      }
      const dead = this.deadzone;
      const lx = pad.axes[0] || 0;
      const ly = pad.axes[1] || 0;
      const rx = pad.axes[2] || 0;
      const ry = pad.axes[3] || 0;
      states.left = lx <= -dead || rx <= -dead;
      states.right = lx >= dead || rx >= dead;
      states.up = ly <= -dead || ry <= -dead;
      states.down = ly >= dead || ry >= dead;
      if (states.left) nowDown.add(this.keys.left);
      if (states.right) nowDown.add(this.keys.right);
      if (states.up) nowDown.add(this.keys.up);
      if (states.down) nowDown.add(this.keys.down);
      const trigL = Math.max(Number(pad.buttons[6]?.value) || 0, Number(pad.axes[4]) || 0);
      const trigR = Math.max(Number(pad.buttons[7]?.value) || 0, Number(pad.axes[5]) || 0);
      if (trigL > 0.5) nowDown.add(this.keys.triggerL);
      if (trigR > 0.5) nowDown.add(this.keys.triggerR);
    }
    const connectedKey = connectedIds.join("|");
    this.connectedStatus = statusList.slice();
    if (connectedKey !== this.connectedKey) {
      this.connectedKey = connectedKey;
      this.connectedIds = connectedIds.slice();
      try {
        this.onGamepadChange?.(statusList.length, statusList.slice());
      } catch {
        /* ignore listener errors */
      }
    }
    for (const id in this.sticks) {
      if (!seen.has(id)) delete this.sticks[id];
    }
    // Key state transitions.
    for (const code of this.pressed) {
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
    for (const code of this.pressed) {
      this.pressed.delete(code);
      dispatchKey("keyup", code);
    }
    this.sticks = {};
    this.activePads.length = 0;
  };
}
