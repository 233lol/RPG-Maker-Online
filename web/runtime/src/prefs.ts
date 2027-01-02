// Per-user/game runtime preferences synced to the server. The boot payload
// carries the cloud copy; changes are posted to /_rmo/api/prefs (last write
// wins) and mirrored into localStorage as an offline fallback.

export type TouchButtonId = "up" | "down" | "left" | "right" | "a" | "b" | "menu" | "fast";
export type TouchVisibility = "auto" | "on" | "off";
export type TouchLayout = "default" | "left";
export type TouchScale = "small" | "medium" | "large";
export type TouchOpacity = "low" | "normal" | "high";
export type TouchPadMode = "buttons" | "joystick";
export type TouchFastMode = "toggle" | "hold";
export type TouchJoystickCenter = "floating" | "fixed";
export type TouchButtonSize = "xsmall" | "small" | "normal" | "large" | "xlarge";
export type GamepadDeadzone = "low" | "medium" | "high";
export interface ExtraTouchKey {
  code: number;
  label: string;
  /** Tap toggles the key instead of only holding it while touched. */
  toggle?: boolean;
}
export type GamepadAction =
  | "a"
  | "b"
  | "fast"
  | "menu"
  | "up"
  | "down"
  | "left"
  | "right"
  | "shoulderL"
  | "shoulderR"
  | "triggerL"
  | "triggerR"
  | "back"
  | "stickL"
  | "stickR";

export interface PointOffset {
  x: number;
  y: number;
}

export interface RuntimePrefs {
  touch?: TouchVisibility;
  layout?: TouchLayout;
  touchScale?: TouchScale;
  touchOpacity?: TouchOpacity;
  touchPadMode?: TouchPadMode;
  touchFastMode?: TouchFastMode;
  touchJoystickDeadzone?: GamepadDeadzone;
  touchJoystickSensitivity?: GamepadDeadzone;
  touchJoystickCenter?: TouchJoystickCenter;
  touchDpadDiagonal?: boolean;
  touchVibration?: boolean;
  pixelated?: boolean;
  autoFullscreen?: boolean;
  hideStatus?: boolean;
  hideGear?: boolean;
  showDebugKeys?: boolean;
  touchPadOffset?: PointOffset;
  touchActionsOffset?: PointOffset;
  buttonSizes?: Partial<Record<TouchButtonId, TouchButtonSize>>;
  extraKeys?: ExtraTouchKey[];
  keys?: Partial<Record<TouchButtonId, number>>;
  gamepad?: boolean;
  gamepadDeadzone?: GamepadDeadzone;
  gamepadVibration?: boolean;
  gamepadKeys?: Partial<Record<GamepadAction, number>>;
}

export const DEFAULT_KEYS: Record<TouchButtonId, number> = {
  up: 38,
  down: 40,
  left: 37,
  right: 39,
  a: 90,
  b: 88,
  menu: 27,
  fast: 16,
};

export const DEFAULT_GAMEPAD_KEYS: Record<GamepadAction, number> = {
  a: 90,
  b: 88,
  fast: 16,
  menu: 27,
  up: 38,
  down: 40,
  left: 37,
  right: 39,
  shoulderL: 33,
  shoulderR: 34,
  triggerL: 33,
  triggerR: 34,
  back: 27,
  stickL: 33,
  stickR: 34,
};

const LOCAL_KEY = "__rmo_runtime_prefs__";
const DIRTY_KEY = "__rmo_runtime_prefs_dirty__";

// Older builds rendered default arrow/PageUp/PageDown mappings as the first
// select option (Z / 90) because those codes were missing from KEY_OPTIONS.
// Saving any setting then persisted all of them as 90, making every gamepad
// button trigger Z. Detect and drop that poisoned legacy mapping on load.
const LEGACY_POISONED_DIRECTIONS = ["up", "down", "left", "right"] as const;
const LEGACY_POISONED_GAMEPAD_ACTIONS: GamepadAction[] = [
  "up",
  "down",
  "left",
  "right",
  "shoulderL",
  "shoulderR",
  "triggerL",
  "triggerR",
  "stickL",
  "stickR",
];

function hasLegacyPoisonedDirections(value: any): boolean {
  return (
    !!value &&
    typeof value === "object" &&
    Number(value.up) === 90 &&
    Number(value.down) === 90 &&
    Number(value.left) === 90 &&
    Number(value.right) === 90
  );
}

function hasLegacyPoisonedGamepadKeys(value: any): boolean {
  return (
    hasLegacyPoisonedDirections(value) &&
    Number(value.shoulderL) === 90 &&
    Number(value.shoulderR) === 90 &&
    Number(value.triggerL) === 90 &&
    Number(value.triggerR) === 90 &&
    Number(value.stickL) === 90 &&
    Number(value.stickR) === 90
  );
}

export function hasLegacyPrefsPoison(input: any): boolean {
  return (
    !!input && typeof input === "object" && (hasLegacyPoisonedDirections(input.keys) || hasLegacyPoisonedGamepadKeys(input.gamepadKeys))
  );
}

function readDirtyFlag(): boolean {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(DIRTY_KEY) === "1";
  } catch {
    return false;
  }
}

function writeDirtyFlag(): void {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(DIRTY_KEY, "1");
  } catch {
    /* ignore */
  }
}

function clearDirtyFlag(): void {
  try {
    if (typeof localStorage !== "undefined") localStorage.removeItem(DIRTY_KEY);
  } catch {
    /* ignore */
  }
}

export function normalizePrefs(input: any): RuntimePrefs {
  const raw = input && typeof input === "object" ? input : {};
  const out: RuntimePrefs = {};
  if (raw.touch === "auto" || raw.touch === "on" || raw.touch === "off") out.touch = raw.touch;
  if (raw.layout === "default" || raw.layout === "left") out.layout = raw.layout;
  if (raw.touchScale === "small" || raw.touchScale === "medium" || raw.touchScale === "large") out.touchScale = raw.touchScale;
  if (raw.touchOpacity === "low" || raw.touchOpacity === "normal" || raw.touchOpacity === "high") out.touchOpacity = raw.touchOpacity;
  if (raw.touchPadMode === "buttons" || raw.touchPadMode === "joystick") out.touchPadMode = raw.touchPadMode;
  if (raw.touchFastMode === "toggle" || raw.touchFastMode === "hold") out.touchFastMode = raw.touchFastMode;
  if (raw.touchJoystickDeadzone === "low" || raw.touchJoystickDeadzone === "medium" || raw.touchJoystickDeadzone === "high") {
    out.touchJoystickDeadzone = raw.touchJoystickDeadzone;
  }
  if (raw.touchJoystickSensitivity === "low" || raw.touchJoystickSensitivity === "medium" || raw.touchJoystickSensitivity === "high") {
    out.touchJoystickSensitivity = raw.touchJoystickSensitivity;
  }
  if (raw.touchJoystickCenter === "floating" || raw.touchJoystickCenter === "fixed") out.touchJoystickCenter = raw.touchJoystickCenter;
  if (typeof raw.touchDpadDiagonal === "boolean") out.touchDpadDiagonal = raw.touchDpadDiagonal;
  if (typeof raw.touchVibration === "boolean") out.touchVibration = raw.touchVibration;
  if (typeof raw.pixelated === "boolean") out.pixelated = raw.pixelated;
  if (typeof raw.autoFullscreen === "boolean") out.autoFullscreen = raw.autoFullscreen;
  if (typeof raw.hideStatus === "boolean") out.hideStatus = raw.hideStatus;
  if (typeof raw.hideGear === "boolean") out.hideGear = raw.hideGear;
  if (typeof raw.showDebugKeys === "boolean") out.showDebugKeys = raw.showDebugKeys;
  if (typeof raw.gamepad === "boolean") out.gamepad = raw.gamepad;
  if (raw.gamepadDeadzone === "low" || raw.gamepadDeadzone === "medium" || raw.gamepadDeadzone === "high") {
    out.gamepadDeadzone = raw.gamepadDeadzone;
  }
  if (typeof raw.gamepadVibration === "boolean") out.gamepadVibration = raw.gamepadVibration;
  const normOffset = (value: any): PointOffset | undefined => {
    if (!value || typeof value !== "object") return undefined;
    const x = Number(value.x);
    const y = Number(value.y);
    if (!Number.isFinite(x) || !Number.isFinite(y)) return undefined;
    const clamp = (n: number) => Math.max(-3000, Math.min(3000, Math.round(n)));
    return { x: clamp(x), y: clamp(y) };
  };
  const padOffset = normOffset(raw.touchPadOffset);
  if (padOffset) out.touchPadOffset = padOffset;
  const actionsOffset = normOffset(raw.touchActionsOffset);
  if (actionsOffset) out.touchActionsOffset = actionsOffset;
  if (raw.buttonSizes && typeof raw.buttonSizes === "object") {
    const sizes: Partial<Record<TouchButtonId, TouchButtonSize>> = {};
    for (const id of Object.keys(DEFAULT_KEYS) as TouchButtonId[]) {
      const v = raw.buttonSizes[id];
      if (v === "xsmall" || v === "small" || v === "normal" || v === "large" || v === "xlarge") sizes[id] = v;
    }
    if (Object.keys(sizes).length) out.buttonSizes = sizes;
  }
  if (Array.isArray(raw.extraKeys)) {
    const extras: ExtraTouchKey[] = [];
    for (const item of raw.extraKeys.slice(0, 16)) {
      let code = NaN;
      let label = "";
      let toggle = false;
      if (typeof item === "number") code = Number(item);
      else if (item && typeof item === "object") {
        code = Number(item.code);
        label = typeof item.label === "string" ? item.label.trim().slice(0, 8) : "";
        toggle = item.toggle === true;
      }
      if (!Number.isInteger(code) || code <= 0 || code > 255) continue;
      if (!label) label = `K${code}`;
      extras.push(toggle ? { code, label, toggle: true } : { code, label });
    }
    if (extras.length) out.extraKeys = extras;
  }
  if (raw.keys && typeof raw.keys === "object") {
    const poisonedDirections = hasLegacyPoisonedDirections(raw.keys);
    const keys: Partial<Record<TouchButtonId, number>> = {};
    for (const id of Object.keys(DEFAULT_KEYS) as TouchButtonId[]) {
      if (poisonedDirections && (LEGACY_POISONED_DIRECTIONS as readonly string[]).includes(id)) continue;
      const v = Number(raw.keys[id]);
      if (Number.isInteger(v) && v > 0 && v < 256) keys[id] = v;
    }
    if (Object.keys(keys).length) out.keys = keys;
  }
  if (raw.gamepadKeys && typeof raw.gamepadKeys === "object") {
    const poisonedGamepad = hasLegacyPoisonedGamepadKeys(raw.gamepadKeys);
    const gkeys: Partial<Record<GamepadAction, number>> = {};
    for (const id of Object.keys(DEFAULT_GAMEPAD_KEYS) as GamepadAction[]) {
      if (poisonedGamepad && LEGACY_POISONED_GAMEPAD_ACTIONS.includes(id)) continue;
      const v = Number(raw.gamepadKeys[id]);
      if (Number.isInteger(v) && v > 0 && v < 256) gkeys[id] = v;
    }
    if (Object.keys(gkeys).length) out.gamepadKeys = gkeys;
  }
  return out;
}

export const PRESET_FORMAT_VERSION = 1;

export function serializePreset(prefs: RuntimePrefs): string {
  return JSON.stringify({ format: "rmo-runtime-preset", version: PRESET_FORMAT_VERSION, prefs: normalizePrefs(prefs) }, null, 2);
}

// parsePreset accepts the JSON produced by serializePreset as well as a plain
// RuntimePrefs object, returning only validated fields (or null when invalid).
export function parsePreset(text: string): RuntimePrefs | null {
  let parsed: any;
  try {
    parsed = JSON.parse(String(text || "").trim());
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
  let raw = parsed;
  if (parsed.prefs !== undefined) {
    if (typeof parsed.prefs !== "object" || parsed.prefs === null || Array.isArray(parsed.prefs)) return null;
    if (parsed.version !== undefined && parsed.version !== PRESET_FORMAT_VERSION) return null;
    raw = parsed.prefs;
  }
  const normalized = normalizePrefs(raw);
  return Object.keys(normalized).length ? normalized : null;
}

export class PrefsStore {
  prefs: RuntimePrefs;
  globalPrefs: RuntimePrefs = {};
  gameDefaults: RuntimePrefs = {};
  version: number;
  globalVersion: number;
  private apiBase: string;
  private saving = false;
  private pending = false;
  private dirty = false;
  private listeners = new Set<(prefs: RuntimePrefs) => void>();
  private retry = () => {
    if (this.dirty && !this.saving) void this.push();
  };
  private onPageHide = () => {
    if (!this.dirty) return;
    try {
      if (typeof fetch !== "function") return;
      writeDirtyFlag();
      void fetch(this.apiBase + "/prefs", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prefs: this.prefs }),
        keepalive: true,
      }).catch(() => {});
    } catch {
      /* best effort during unload */
    }
  };
  private onStorage = (ev: StorageEvent) => {
    try {
      if (ev.key !== LOCAL_KEY && ev.key !== null) return;
      let next: RuntimePrefs;
      if (ev.newValue === null) next = {};
      else next = normalizePrefs(JSON.parse(ev.newValue));
      this.prefs = next;
      for (const fn of Array.from(this.listeners)) {
        try {
          fn(this.prefs);
        } catch {
          /* ignore listener errors */
        }
      }
    } catch {
      /* ignore malformed storage event */
    }
  };

  subscribe(fn: (prefs: RuntimePrefs) => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  constructor(apiBase: string, bootPrefs: any, bootVersion: number, bootGlobalPrefs?: any, bootGlobalVersion = 0, bootGamePrefs?: any) {
    this.apiBase = apiBase;
    this.version = bootVersion || 0;
    this.globalVersion = bootGlobalVersion || 0;
    const gameRaw = bootPrefs && typeof bootPrefs === "object" ? bootPrefs : {};
    const gamePoisoned = hasLegacyPrefsPoison(gameRaw) || hasLegacyPrefsPoison(bootGamePrefs);
    this.gameDefaults = normalizePrefs(bootGamePrefs);
    this.globalPrefs = normalizePrefs(bootGlobalPrefs);
    const base = { ...this.gameDefaults, ...this.globalPrefs };
    let local: any = null;
    const hasPendingLocal = this.version > 0 ? readDirtyFlag() : true;
    if (hasPendingLocal) {
      try {
        const raw = localStorage.getItem(LOCAL_KEY);
        if (raw) local = JSON.parse(raw);
      } catch {
        /* ignore */
      }
    }
    const localPoisoned = hasLegacyPrefsPoison(local);
    if (this.version > 0 && !local && !gamePoisoned) {
      this.prefs = normalizePrefs({ ...base, ...gameRaw });
    } else {
      this.prefs = normalizePrefs(local ? { ...base, ...local } : { ...base, ...gameRaw });
      // Adopt unsent local prefs from a previous session / first boot, or
      // persist repaired prefs so the legacy all-Z mapping is removed remotely.
      if (local || gamePoisoned || localPoisoned) {
        try {
          localStorage.setItem(LOCAL_KEY, JSON.stringify(this.prefs));
        } catch {
          /* ignore */
        }
        this.dirty = true;
        writeDirtyFlag();
        void this.push();
      }
    }
    try {
      if (typeof window !== "undefined") {
        window.addEventListener("online", this.retry);
        window.addEventListener("storage", this.onStorage);
        window.addEventListener("pagehide", this.onPageHide);
        window.addEventListener("beforeunload", this.onPageHide);
      }
      if (typeof document !== "undefined") {
        document.addEventListener("visibilitychange", () => {
          if (document.visibilityState === "visible") this.retry();
        });
      }
    } catch {
      /* non-browser environment */
    }
  }

  update(patch: Partial<RuntimePrefs>) {
    this.prefs = normalizePrefs({ ...this.prefs, ...patch });
    try {
      localStorage.setItem(LOCAL_KEY, JSON.stringify(this.prefs));
    } catch {
      /* ignore */
    }
    writeDirtyFlag();
    this.dirty = true;
    void this.push();
  }

  // Saves the current prefs as the per-user defaults inherited by games
  // without their own saved prefs.
  async saveGlobal(): Promise<boolean> {
    const snapshot = normalizePrefs(this.prefs);
    try {
      const res = await fetch(this.apiBase + "/prefs/global", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prefs: snapshot }),
      });
      if (!res.ok) return false;
      this.globalPrefs = snapshot;
      try {
        const data = await res.json();
        if (typeof data.version === "number") this.globalVersion = data.version;
      } catch {
        /* ignore */
      }
      return true;
    } catch {
      return false;
    }
  }

  // Replaces the current game's prefs with the game defaults plus the last
  // loaded user-wide defaults.
  resetToGlobalDefaults(): boolean {
    const merged = normalizePrefs({ ...this.gameDefaults, ...this.globalPrefs });
    if (!Object.keys(merged).length) return false;
    this.prefs = merged;
    try {
      localStorage.setItem(LOCAL_KEY, JSON.stringify(this.prefs));
    } catch {
      /* ignore */
    }
    writeDirtyFlag();
    this.dirty = true;
    void this.push();
    return true;
  }

  private async push() {
    if (this.saving) {
      this.pending = true;
      return;
    }
    this.saving = true;
    this.dirty = true;
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    const timeout =
      controller && typeof setTimeout === "function"
        ? setTimeout(() => {
            try {
              controller.abort();
            } catch {
              /* ignore */
            }
          }, 15000)
        : null;
    try {
      const res = await fetch(this.apiBase + "/prefs", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prefs: this.prefs }),
        signal: controller?.signal,
      });
      if (res.ok) {
        if (!this.pending) {
          this.dirty = false;
          clearDirtyFlag();
        }
        try {
          const data = await res.json();
          if (typeof data.version === "number") this.version = data.version;
        } catch {
          /* ignore */
        }
      }
    } catch {
      /* offline: local copy remains; retried on online/visibility or next change */
    } finally {
      if (timeout !== null) clearTimeout(timeout);
      this.saving = false;
      if (this.pending) {
        this.pending = false;
        void this.push();
      }
    }
  }
}
