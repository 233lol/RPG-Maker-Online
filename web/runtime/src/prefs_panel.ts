import {
  DEFAULT_KEYS,
  DEFAULT_GAMEPAD_KEYS,
  PrefsStore,
  parsePreset,
  serializePreset,
  type GamepadAction,
  type ExtraTouchKey,
  type GamepadDeadzone,
  type RuntimePrefs,
  type TouchButtonId,
  type TouchButtonSize,
  type TouchFastMode,
  type TouchJoystickCenter,
  type TouchLayout,
  type TouchOpacity,
  type TouchPadMode,
  type TouchScale,
  type TouchVisibility,
} from "./prefs";
import { KEY_OPTIONS } from "./input";
import { enterFullscreen, exitFullscreen, isDisplayFullscreen, isFullscreen } from "./fullscreen";
import { t } from "./i18n";
import { BUTTON_LABELS, GAMEPAD_KEY_LABELS, PREFS_GEAR_CSS, PREFS_PANEL_CSS } from "./prefs_panel_assets";

const FOCUSABLE_SELECTOR =
  'button:not([disabled]), select:not([disabled]), input:not([disabled]), textarea:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])';

const GEAR_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M19.4 13a7.8 7.8 0 0 0 0-2l2-1.5-2-3.4-2.4 1a7.6 7.6 0 0 0-1.7-1L15 3.5h-4l-.3 2.6a7.6 7.6 0 0 0-1.7 1l-2.4-1-2 3.4 2 1.5a7.8 7.8 0 0 0 0 2l-2 1.5 2 3.4 2.4-1a7.6 7.6 0 0 0 1.7 1l.3 2.6h4l.3-2.6a7.6 7.6 0 0 0 1.7-1l2.4 1 2-3.4-2-1.5ZM13 15.5a3.5 3.5 0 1 1 0-7 3.5 3.5 0 0 1 0 7Z" fill="currentColor"/></svg>`;

function createGearButton(): HTMLButtonElement {
  const gear = document.createElement("button");
  gear.type = "button";
  gear.className = "gear";
  gear.title = t("Runtime settings");
  gear.setAttribute("aria-label", t("Runtime settings"));
  gear.innerHTML = GEAR_SVG;
  return gear;
}

export interface PrefsLauncher {
  gear: HTMLButtonElement;
  remove: () => void;
}

/** Lightweight gear shown until the full settings panel is built on demand. */
export function createPrefsLauncher(root: ShadowRoot, onActivate: () => void): PrefsLauncher {
  const style = document.createElement("style");
  style.textContent = PREFS_GEAR_CSS;
  root.appendChild(style);
  const gear = createGearButton();
  gear.addEventListener("click", onActivate);
  root.appendChild(gear);
  // Mirror the panel's hidden-gear triple-tap shortcut while only the
  // launcher exists, so hideGear users can still open settings.
  let cornerTaps: number[] = [];
  const onPointerDown = (e: PointerEvent) => {
    if (!gear.classList.contains("hidden-gear")) return;
    const w = window.innerWidth || document.documentElement.clientWidth || 0;
    if (e.clientX < w - 64 || e.clientY > 64) return;
    const now = Date.now();
    cornerTaps = cornerTaps.filter((t) => now - t < 2000);
    cornerTaps.push(now);
    if (cornerTaps.length >= 3) {
      cornerTaps = [];
      onActivate();
    }
  };
  try {
    document.addEventListener("pointerdown", onPointerDown, true);
  } catch {
    /* ignore */
  }
  return {
    gear,
    remove() {
      try {
        document.removeEventListener("pointerdown", onPointerDown, true);
      } catch {
        /* ignore */
      }
      try {
        gear.remove();
      } catch {
        /* ignore */
      }
      try {
        style.remove();
      } catch {
        /* ignore */
      }
    },
  };
}

export function handlePrefsModalKeydown(event: KeyboardEvent, modal: HTMLElement, active: Element | null, onClose: () => void): void {
  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    onClose();
    return;
  }
  if (event.key !== "Tab") return;
  const focusables = Array.from(modal.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => !el.closest("[hidden]") && el.getAttribute("aria-hidden") !== "true"
  );
  if (!focusables.length) {
    event.preventDefault();
    try {
      modal.focus({ preventScroll: true });
    } catch {
      /* ignore */
    }
    return;
  }
  const first = focusables[0];
  const last = focusables[focusables.length - 1];
  const inside = !!active && modal.contains(active);
  if (!inside) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
    return;
  }
  if (event.shiftKey && active === first) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && active === last) {
    event.preventDefault();
    first.focus();
  }
}

export interface RuntimeStatusSnapshot {
  sync: string;
  storage: string;
  gamepads: string;
  pendingFiles?: string[];
}

export interface PrefsPanelActions {
  onSyncNow?: () => void;
  onReturnToManager?: () => void;
  onEditTouchLayout?: () => void;
  onClearPluginStorage?: () => void;
  onClearAssetCache?: () => void;
  onToggleSyncPause?: () => void;
  isSyncPaused?: () => boolean;
  onCancelPendingFile?: (name: string) => void;
  onOpenCheat?: () => void;
  onToggleFullscreen?: () => boolean | Promise<boolean>;
  getStatus?: () => RuntimeStatusSnapshot;
  getDiagnostics?: () => string;
  confirm?: (title: string, message: string, confirmLabel: string, cancelLabel: string, danger?: boolean) => Promise<boolean>;
  notify?: (message: string) => void;
}

export class PrefsPanel {
  private host: HTMLElement;
  private root: ShadowRoot;
  private store: PrefsStore;
  private onChange: (prefs: RuntimePrefs) => void;
  private actions: PrefsPanelActions;
  private backdrop: HTMLElement;
  private gear: HTMLButtonElement;
  private cheatBtn: HTMLButtonElement | null = null;
  private gearHidden = false;
  private cheatReady = false;
  private statusTimer: number | null = null;
  private lastTab = "general";
  private observedBody: HTMLElement | null = null;
  private domObserver: MutationObserver | null = null;

  constructor(store: PrefsStore, onChange: (prefs: RuntimePrefs) => void, actions: PrefsPanelActions = {}, sharedRoot?: ShadowRoot) {
    this.store = store;
    this.onChange = onChange;
    this.actions = actions;
    if (sharedRoot) {
      this.root = sharedRoot;
      this.host = sharedRoot.host as HTMLElement;
    } else {
      this.host = document.createElement("div");
      this.host.id = "rmo-prefs-host";
      this.host.setAttribute("style", "position:fixed;inset:0;width:0;height:0;z-index:2147483647;pointer-events:none;");
      this.root = this.host.attachShadow({ mode: "open" });
    }
    const style = document.createElement("style");
    style.textContent = PREFS_PANEL_CSS;
    this.root.appendChild(style);

    const gear = createGearButton();
    this.gear = gear;
    this.root.appendChild(gear);

    if (this.actions.onOpenCheat) {
      const cheatBtn = document.createElement("button");
      cheatBtn.type = "button";
      cheatBtn.className = "cheat-fab";
      cheatBtn.title = t("Open cheat menu");
      cheatBtn.setAttribute("aria-label", t("Open cheat menu"));
      cheatBtn.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7.5 5.5 9 2l1.5 3.5L14 7l-3.5 1.5L9 12 7.5 8.5 4 7l3.5-1.5ZM16 12l1 2.5 2.5 1-2.5 1L16 19l-1-2.5-2.5-1 2.5-1L16 12ZM15.5 3l.8 1.7L18 5.5l-1.7.8L15.5 8l-.8-1.7L13 5.5l1.7-.8L15.5 3Z" fill="currentColor"/></svg><span>${t("Cheat")}</span>`;
      cheatBtn.style.display = "none";
      cheatBtn.addEventListener("click", () => this.actions.onOpenCheat?.());
      this.cheatBtn = cheatBtn;
      this.root.appendChild(cheatBtn);
    }

    this.backdrop = document.createElement("div");
    this.backdrop.className = "backdrop";
    this.backdrop.setAttribute("role", "dialog");
    this.backdrop.setAttribute("aria-modal", "true");
    this.backdrop.setAttribute("aria-labelledby", "rmo-prefs-title");
    this.root.appendChild(this.backdrop);
    gear.addEventListener("click", () => this.open());

    // When the gear is hidden for immersive mode, a quick triple-tap in the
    // top-right corner reopens settings.
    let cornerTaps: number[] = [];
    try {
      document.addEventListener(
        "pointerdown",
        (e: PointerEvent) => {
          if (!this.gearHidden) return;
          const w = window.innerWidth || document.documentElement.clientWidth || 0;
          if (e.clientX < w - 64 || e.clientY > 64) return;
          const now = Date.now();
          cornerTaps = cornerTaps.filter((t) => now - t < 2000);
          cornerTaps.push(now);
          if (cornerTaps.length >= 3) {
            cornerTaps = [];
            this.open();
          }
        },
        true
      );
    } catch {
      /* ignore */
    }

    if (!sharedRoot) {
      for (const ev of [
        "keydown",
        "keyup",
        "keypress",
        "mousedown",
        "mouseup",
        "click",
        "pointerdown",
        "pointerup",
        "touchstart",
        "touchend",
        "wheel",
        "contextmenu",
      ]) {
        this.host.addEventListener(ev, (e) => e.stopPropagation());
      }
      document.addEventListener("fullscreenchange", () => this.reattach());
      document.addEventListener("visibilitychange", () => {
        if (document.visibilityState !== "hidden") this.reattach();
      });
      window.setInterval(() => {
        if (document.visibilityState !== "hidden") this.reattach();
      }, 5000);
      try {
        const MO: any = (window as any).MutationObserver || (typeof MutationObserver !== "undefined" ? MutationObserver : null);
        if (MO) {
          this.domObserver = new MO(() => this.reattach());
          this.watchBody();
        }
      } catch {
        /* ignore */
      }
      this.reattach();
    }
  }

  setTouchVisible(visible: boolean) {
    this.host.dataset.touch = visible ? "1" : "0";
  }

  setGearVisible(visible: boolean) {
    this.gearHidden = !visible;
    this.gear.classList.toggle("hidden-gear", !visible);
    this.gear.tabIndex = visible ? 0 : -1;
    this.gear.setAttribute("aria-hidden", visible ? "false" : "true");
    this.updateCheatButton();
  }

  setCheatVisible(visible: boolean) {
    this.cheatReady = visible;
    this.updateCheatButton();
  }

  private updateCheatButton() {
    if (!this.cheatBtn) return;
    this.cheatBtn.style.display = this.cheatReady && !this.gearHidden ? "" : "none";
  }

  openPanel() {
    this.open();
  }

  private watchBody() {
    const body = document.body;
    if (!this.domObserver || !body || this.observedBody === body) return;
    try {
      this.domObserver.disconnect();
      const root = document.documentElement;
      if (root) this.domObserver.observe(root, { childList: true });
      this.domObserver.observe(body, { childList: true });
      this.observedBody = body;
    } catch {
      /* ignore */
    }
  }

  reattach() {
    const target = (document.fullscreenElement as HTMLElement | null) || document.body || document.documentElement;
    if (target && this.host.parentElement !== target) target.appendChild(this.host);
    this.watchBody();
  }

  private open() {
    if (this.backdrop.classList.contains("show")) {
      try {
        this.backdrop.querySelector<HTMLButtonElement>('[data-action="close-top"]')?.focus({ preventScroll: true });
      } catch {
        /* ignore */
      }
      return;
    }
    const p = this.store.prefs;
    const modal = document.createElement("div");
    modal.className = "modal";
    const touchVal = p.touch || "auto";
    const layoutVal = p.layout || "default";
    const padModeVal = p.touchPadMode === "joystick" ? "joystick" : "buttons";
    const fastModeVal = p.touchFastMode === "hold" ? "hold" : "toggle";
    const joyDeadzoneVal = p.touchJoystickDeadzone || "medium";
    const joySensitivityVal = p.touchJoystickSensitivity || "medium";
    const joyCenterVal = p.touchJoystickCenter === "fixed" ? "fixed" : "floating";
    const dpadDiagonalVal = !!p.touchDpadDiagonal;
    const scaleVal = p.touchScale || "medium";
    const opacityVal = p.touchOpacity || "normal";
    const touchVibrationVal = p.touchVibration !== false;
    const pixelatedVal = !!p.pixelated;
    const autoFullscreenVal = p.autoFullscreen !== false;
    const hideStatusVal = !!p.hideStatus;
    const hideGearVal = !!p.hideGear;
    const debugKeysVal = !!p.showDebugKeys;
    const gamepadVal = p.gamepad !== false;
    const deadzoneVal = p.gamepadDeadzone || "medium";
    const vibrationVal = p.gamepadVibration !== false;
    const keys = { ...DEFAULT_KEYS, ...(p.keys || {}) };
    const buttonSizes = p.buttonSizes || {};
    const extraKeysText = (p.extraKeys || []).map((k) => `${k.code}:${k.label}${k.toggle ? ":toggle" : ""}`).join(", ");
    const gkeys: Record<GamepadAction, number> = { ...DEFAULT_GAMEPAD_KEYS };
    for (const id of Object.keys(DEFAULT_GAMEPAD_KEYS) as GamepadAction[]) {
      if ((id as string) in keys) gkeys[id] = (keys as any)[id];
      if (p.gamepadKeys && typeof p.gamepadKeys[id] === "number") gkeys[id] = p.gamepadKeys[id]!;
    }
    const initialGkeys: Record<GamepadAction, number> = { ...gkeys };
    // Installed PWAs launched in display-mode: fullscreen are already
    // immersive; requesting DOM fullscreen there would trigger the browser's
    // native fullscreen toast/UI again, so hide the in-game fullscreen toggle.
    const displayFullscreen = isDisplayFullscreen();
    const keyOptions = (selected: number) => {
      let options = KEY_OPTIONS;
      if (selected > 0 && !KEY_OPTIONS.some((o) => o.code === selected)) {
        // Preserve unknown/custom key codes instead of letting the browser
        // fall back to the first option when the user saves the panel.
        options = [...KEY_OPTIONS, { code: selected, label: `#${selected}` }];
      }
      return options.map((o) => `<option value="${o.code}"${o.code === selected ? " selected" : ""}>${o.label}</option>`).join("");
    };
    modal.innerHTML = `
      <div class="modal-head">
        <div class="modal-title-row">
          <h3 id="rmo-prefs-title">${t("Runtime settings")}</h3>
          <button type="button" class="modal-close" data-action="close-top" aria-label="${t("Close")}" title="${t("Close")}">×</button>
        </div>
        <div class="tabs" role="tablist" aria-label="${t("Settings categories")}">
          <button type="button" class="tab active" role="tab" id="rmo-prefs-tab-general" data-tab="general" aria-controls="tab-panel-general" aria-selected="true">${t("General")}</button>
          <button type="button" class="tab" role="tab" id="rmo-prefs-tab-touch" data-tab="touch" aria-controls="tab-panel-touch" aria-selected="false" tabindex="-1">${t("Touch keys")}</button>
          <button type="button" class="tab" role="tab" id="rmo-prefs-tab-gamepad" data-tab="gamepad" aria-controls="tab-panel-gamepad" aria-selected="false" tabindex="-1">${t("Gamepad")}</button>
          <button type="button" class="tab" role="tab" id="rmo-prefs-tab-sync" data-tab="sync" aria-controls="tab-panel-sync" aria-selected="false" tabindex="-1">${t("Sync & config")}</button>
        </div>
      </div>
      <div class="panel" id="tab-panel-general" data-panel="general" role="tabpanel" aria-labelledby="rmo-prefs-tab-general">
      <div class="row"><label for="rmo-pref-touch">${t("Touch controls")}</label>
        <select id="rmo-pref-touch" data-field="touch">
          <option value="auto"${touchVal === "auto" ? " selected" : ""}>${t("Auto")}</option>
          <option value="on"${touchVal === "on" ? " selected" : ""}>${t("Always on")}</option>
          <option value="off"${touchVal === "off" ? " selected" : ""}>${t("Hidden")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-layout">${t("Pad layout")}</label>
        <select id="rmo-pref-layout" data-field="layout">
          <option value="default"${layoutVal === "default" ? " selected" : ""}>${t("prefs.layout.dpadLeft")}</option>
          <option value="left"${layoutVal === "left" ? " selected" : ""}>${t("D-pad right (left-handed)")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-pad-mode">${t("D-pad style")}</label>
        <select id="rmo-pref-pad-mode" data-field="touchPadMode">
          <option value="buttons"${padModeVal === "buttons" ? " selected" : ""}>${t("Four buttons")}</option>
          <option value="joystick"${padModeVal === "joystick" ? " selected" : ""}>${t("Virtual joystick")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-dpad-diagonal">${t("D-pad sliding diagonals")}</label>
        <input id="rmo-pref-dpad-diagonal" type="checkbox" data-field="touchDpadDiagonal"${dpadDiagonalVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-joy-origin">${t("Joystick origin")}</label>
        <select id="rmo-pref-joy-origin" data-field="touchJoystickCenter">
          <option value="floating"${joyCenterVal === "floating" ? " selected" : ""}>${t("Floating center")}</option>
          <option value="fixed"${joyCenterVal === "fixed" ? " selected" : ""}>${t("Fixed center")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-joy-deadzone">${t("Joystick deadzone")}</label>
        <select id="rmo-pref-joy-deadzone" data-field="touchJoystickDeadzone">
          <option value="low"${joyDeadzoneVal === "low" ? " selected" : ""}>${t("Small (more sensitive)")}</option>
          <option value="medium"${joyDeadzoneVal === "medium" ? " selected" : ""}>${t("Medium")}</option>
          <option value="high"${joyDeadzoneVal === "high" ? " selected" : ""}>${t("Large (less drift)")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-joy-sensitivity">${t("Joystick sensitivity")}</label>
        <select id="rmo-pref-joy-sensitivity" data-field="touchJoystickSensitivity">
          <option value="low"${joySensitivityVal === "low" ? " selected" : ""}>${t("Low")}</option>
          <option value="medium"${joySensitivityVal === "medium" ? " selected" : ""}>${t("Medium")}</option>
          <option value="high"${joySensitivityVal === "high" ? " selected" : ""}>${t("High")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-fast-mode">${t("Fast button mode")}</label>
        <select id="rmo-pref-fast-mode" data-field="touchFastMode">
          <option value="toggle"${fastModeVal === "toggle" ? " selected" : ""}>${t("Tap to toggle")}</option>
          <option value="hold"${fastModeVal === "hold" ? " selected" : ""}>${t("Press and hold")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-touch-scale">${t("Touch control size")}</label>
        <select id="rmo-pref-touch-scale" data-field="touchScale">
          <option value="small"${scaleVal === "small" ? " selected" : ""}>${t("Small")}</option>
          <option value="medium"${scaleVal === "medium" ? " selected" : ""}>${t("Medium")}</option>
          <option value="large"${scaleVal === "large" ? " selected" : ""}>${t("Large")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-touch-opacity">${t("Touch control opacity")}</label>
        <select id="rmo-pref-touch-opacity" data-field="touchOpacity">
          <option value="low"${opacityVal === "low" ? " selected" : ""}>${t("Low")}</option>
          <option value="normal"${opacityVal === "normal" ? " selected" : ""}>${t("Normal")}</option>
          <option value="high"${opacityVal === "high" ? " selected" : ""}>${t("High")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-touch-vibration">${t("Touch vibration feedback")}</label>
        <input id="rmo-pref-touch-vibration" type="checkbox" data-field="touchVibration"${touchVibrationVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-pixelated">${t("Pixelated scaling (pixel-art games)")}</label>
        <input id="rmo-pref-pixelated" type="checkbox" data-field="pixelated"${pixelatedVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-auto-fullscreen">${t("Auto fullscreen on start")}</label>
        <input id="rmo-pref-auto-fullscreen" type="checkbox" data-field="autoFullscreen"${autoFullscreenVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-hide-status">${t("Hide sync status pill")}</label>
        <input id="rmo-pref-hide-status" type="checkbox" data-field="hideStatus"${hideStatusVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-hide-gear">${t("Hide settings gear (immersive)")}</label>
        <input id="rmo-pref-hide-gear" type="checkbox" data-field="hideGear"${hideGearVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-show-debug">${t("Show F5/F8 debug keys")}</label>
        <input id="rmo-pref-show-debug" type="checkbox" data-field="showDebugKeys"${debugKeysVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-save-global">${t("Also save as default for all games")}</label>
        <input id="rmo-pref-save-global" type="checkbox" data-field="saveGlobal" />
      </div>
      </div>
      <div class="panel" id="tab-panel-touch" data-panel="touch" role="tabpanel" aria-labelledby="rmo-prefs-tab-touch" hidden>
      <div class="section-title">${t("Touch key mapping")}</div>
      <div class="keys">
        ${BUTTON_LABELS.map(
          (b) =>
            `<div class="row"><label for="rmo-pref-key-${b.id}">${t(b.label)}</label><select id="rmo-pref-key-${b.id}" data-key="${b.id}">${keyOptions(keys[b.id])}</select></div>`
        ).join("")}
      </div>
      <div class="section-title">${t("Touch button sizes")}</div>
      <div class="keys">
        ${BUTTON_LABELS.map((b) => {
          const val = buttonSizes[b.id] || "normal";
          return `<div class="row"><label for="rmo-pref-size-${b.id}">${t(b.label)}</label><select id="rmo-pref-size-${b.id}" data-btnsize="${b.id}">
            <option value="xsmall"${val === "xsmall" ? " selected" : ""}>${t("XS")}</option>
            <option value="small"${val === "small" ? " selected" : ""}>${t("Small")}</option>
            <option value="normal"${val === "normal" ? " selected" : ""}>${t("Normal")}</option>
            <option value="large"${val === "large" ? " selected" : ""}>${t("Large")}</option>
            <option value="xlarge"${val === "xlarge" ? " selected" : ""}>${t("XL")}</option>
          </select></div>`;
        }).join("")}
      </div>
      <div class="row"><label for="rmo-pref-extra-keys">${t("Custom extra keys (code:label, comma separated)")}</label>
        <input id="rmo-pref-extra-keys" type="text" data-field="extraKeys" value="${extraKeysText.replace(/"/g, "&quot;")}" placeholder="117:F6, 118:F7:toggle" />
      </div>
      <div class="tip">${t("Append :toggle to an extra key to keep it pressed until tapped again")}</div>
      </div>
      <div class="panel" id="tab-panel-gamepad" data-panel="gamepad" role="tabpanel" aria-labelledby="rmo-prefs-tab-gamepad" hidden>
      <div class="row"><label for="rmo-pref-gamepad">${t("Native gamepad (Gamepad API)")}</label>
        <input id="rmo-pref-gamepad" type="checkbox" data-field="gamepad"${gamepadVal ? " checked" : ""} />
      </div>
      <div class="row"><label for="rmo-pref-deadzone">${t("Gamepad stick deadzone")}</label>
        <select id="rmo-pref-deadzone" data-field="gamepadDeadzone">
          <option value="low"${deadzoneVal === "low" ? " selected" : ""}>${t("Small (more sensitive)")}</option>
          <option value="medium"${deadzoneVal === "medium" ? " selected" : ""}>${t("Medium")}</option>
          <option value="high"${deadzoneVal === "high" ? " selected" : ""}>${t("Large (less drift)")}</option>
        </select>
      </div>
      <div class="row"><label for="rmo-pref-vibration">${t("Gamepad vibration")}</label>
        <input id="rmo-pref-vibration" type="checkbox" data-field="gamepadVibration"${vibrationVal ? " checked" : ""} />
      </div>
      <div class="section-title">${t("Native gamepad mapping (overrides touch keys)")}</div>
      <div class="keys">
        ${GAMEPAD_KEY_LABELS.map(
          (b) =>
            `<div class="row"><label for="rmo-pref-gkey-${b.id}">${t(b.label)}</label><select id="rmo-pref-gkey-${b.id}" data-gkey="${b.id}">${keyOptions(gkeys[b.id])}</select></div>`
        ).join("")}
      </div>
      </div>
      <div class="panel" id="tab-panel-sync" data-panel="sync" role="tabpanel" aria-labelledby="rmo-prefs-tab-sync" hidden>
      <div class="status" data-field="status">${t("Loading runtime status…")}</div>
      <div class="pending" data-field="pending"></div>
      <div class="section-title">${t("Sync and display")}</div>
      <div class="quick">
        <button type="button" class="btn ghost" data-action="sync">${t("Sync now")}</button>
        <button type="button" class="btn ghost" data-action="pause">${this.actions.isSyncPaused?.() ? t("Resume sync") : t("Pause sync")}</button>
        <button type="button" class="btn ghost" data-action="edit-layout">${t("Move touch controls")}</button>
        <button type="button" class="btn ghost" data-action="orientation">${t("Lock landscape")}</button>
        ${displayFullscreen ? "" : `<button type="button" class="btn ghost" data-action="fullscreen">${isFullscreen(document) ? t("Exit fullscreen") : t("Enter fullscreen")}</button>`}
        <button type="button" class="btn ghost" data-action="manager">${t("Return to manager")}</button>
      </div>
      <div class="section-title">${t("Runtime diagnostics")}</div>
      <pre class="status diagnostics" data-field="diagnostics">${t("Loading runtime status…")}</pre>
      <div class="preset-actions">
        <button type="button" class="btn ghost" data-action="copy-diagnostics">${t("Copy diagnostics")}</button>
      </div>
      <div class="section-title">${t("Import / export settings")}</div>
      <textarea data-field="preset" aria-label="${t("Import / export settings")}" rows="3" placeholder="${t("Click Export saved settings to generate text, or paste a preset and click Apply (only fields present in the preset are overwritten)")}"></textarea>
      <div class="preset-actions">
        <button type="button" class="btn ghost" data-action="export-preset">${t("Export saved settings")}</button>
        <button type="button" class="btn ghost" data-action="apply-preset">${t("Apply pasted settings")}</button>
      </div>
      <div class="section-title">${t("Defaults and cleanup")}</div>
      <div class="quick">
        <button type="button" class="btn ghost" data-action="global-defaults">${t("Load global defaults")}</button>
        <button type="button" class="btn ghost" data-action="reset">${t("Reset defaults")}</button>
        <button type="button" class="btn ghost" data-action="clear-storage">${t("Clear plugin storage")}</button>
        <button type="button" class="btn ghost" data-action="clear-asset-cache">${t("Clear browser asset cache")}</button>
      </div>
      <div class="tip">${t("Settings are saved per account and game in the cloud and restored on other devices. Key mappings only affect the runtime pads and never modify game files.")}</div>
      </div>
      <div class="actions">
        <button type="button" class="btn ghost" data-action="cancel">${t("Cancel")}</button>
        <button type="button" class="btn" data-action="save">${t("Save")}</button>
      </div>`;
    this.backdrop.innerHTML = "";
    this.backdrop.appendChild(modal);
    this.backdrop.classList.add("show");
    const tabs = Array.from(modal.querySelectorAll<HTMLButtonElement>("[data-tab]"));
    const panels = Array.from(modal.querySelectorAll<HTMLElement>("[data-panel]"));
    const selectTab = (name: string) => {
      let matched = false;
      for (const tab of tabs) {
        const active = tab.dataset.tab === name;
        if (active) matched = true;
        tab.classList.toggle("active", active);
        tab.setAttribute("aria-selected", active ? "true" : "false");
        tab.tabIndex = active ? 0 : -1;
      }
      if (!matched) return;
      this.lastTab = name;
      for (const panel of panels) panel.hidden = panel.dataset.panel !== name;
      modal.scrollTop = 0;
    };
    for (const tab of tabs) {
      tab.addEventListener("click", () => selectTab(tab.dataset.tab || "general"));
      tab.addEventListener("keydown", (e) => {
        if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
        e.preventDefault();
        const idx = tabs.indexOf(tab);
        if (idx < 0) return;
        const next = tabs[(idx + (e.key === "ArrowRight" ? 1 : tabs.length - 1)) % tabs.length];
        selectTab(next.dataset.tab || "general");
        next.focus();
      });
    }
    selectTab(this.lastTab);
    try {
      modal.querySelector<HTMLButtonElement>('[data-action="close-top"]')?.focus({ preventScroll: true });
    } catch {
      /* ignore */
    }

    let keyTarget: EventTarget | null = null;
    let onModalKeydown: ((e: Event) => void) | null = null;
    let onFsChange: (() => void) | null = null;
    const close = () => {
      if (keyTarget && onModalKeydown) {
        try {
          keyTarget.removeEventListener("keydown", onModalKeydown, true);
        } catch {
          /* ignore */
        }
      }
      if (onFsChange) {
        try {
          document.removeEventListener("fullscreenchange", onFsChange);
          document.removeEventListener("webkitfullscreenchange", onFsChange);
        } catch {
          /* ignore */
        }
        onFsChange = null;
      }
      if (this.statusTimer !== null) {
        clearInterval(this.statusTimer);
        this.statusTimer = null;
      }
      this.backdrop.classList.remove("show");
      this.backdrop.innerHTML = "";
      if (!this.gearHidden) {
        try {
          this.gear?.focus({ preventScroll: true });
        } catch {
          /* ignore */
        }
      }
    };
    keyTarget = typeof window !== "undefined" ? window : typeof document !== "undefined" ? document : null;
    onModalKeydown = (e: Event) => {
      // A nested confirmation dialog is topmost and owns Escape/Tab.
      if (this.root.querySelector(".choice-backdrop")) return;
      const active = (this.root.activeElement as Element | null) || null;
      handlePrefsModalKeydown(e as KeyboardEvent, modal, active, close);
    };
    if (keyTarget && onModalKeydown) {
      try {
        keyTarget.addEventListener("keydown", onModalKeydown, true);
      } catch {
        /* ignore */
      }
    }
    const statusEl = modal.querySelector<HTMLElement>('[data-field="status"]');
    const pendingEl = modal.querySelector<HTMLElement>('[data-field="pending"]');
    const diagEl = modal.querySelector<HTMLElement>('[data-field="diagnostics"]');
    const syncPanel = modal.querySelector<HTMLElement>('[data-panel="sync"]');
    let lastStatusText = "";
    let lastDiagText = "";
    const renderStatus = () => {
      if (!statusEl || !this.actions.getStatus) return;
      if (syncPanel && syncPanel.hidden) return;
      try {
        const s = this.actions.getStatus();
        const statusText = `${t("Save sync")}: ${s.sync}\n${t("Plugin storage")}: ${s.storage}\n${t("Gamepads")}: ${s.gamepads}`;
        if (statusText !== lastStatusText) {
          lastStatusText = statusText;
          statusEl.textContent = statusText;
        }
        if (diagEl && this.actions.getDiagnostics) {
          const diagText = this.actions.getDiagnostics();
          if (diagText !== lastDiagText) {
            lastDiagText = diagText;
            diagEl.textContent = diagText;
          }
        }
        if (pendingEl) {
          const files = s.pendingFiles || [];
          const key = files.join("\n");
          if (pendingEl.dataset.key !== key) {
            pendingEl.dataset.key = key;
            pendingEl.innerHTML = "";
            for (const name of files) {
              const row = document.createElement("div");
              row.className = "pending-row";
              const label = document.createElement("span");
              label.textContent = name;
              const btn = document.createElement("button");
              btn.type = "button";
              btn.textContent = t("Cancel");
              btn.addEventListener("click", () => {
                this.actions.onCancelPendingFile?.(name);
                renderStatus();
              });
              row.append(label, btn);
              pendingEl.appendChild(row);
            }
          }
        }
      } catch {
        /* ignore status errors */
      }
    };
    renderStatus();
    if (this.statusTimer !== null) clearInterval(this.statusTimer);
    this.statusTimer = window.setInterval(renderStatus, 500);
    modal.querySelector<HTMLButtonElement>('[data-action="copy-diagnostics"]')?.addEventListener("click", (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const text = diagEl ? diagEl.textContent || "" : "";
      const done = (label: string) => {
        btn.textContent = label;
        setTimeout(() => {
          if (btn.isConnected) btn.textContent = t("Copy diagnostics");
        }, 1600);
      };
      try {
        const clip = typeof navigator !== "undefined" ? (navigator as any).clipboard : null;
        if (clip && typeof clip.writeText === "function") {
          void clip.writeText(text).then(
            () => done(t("Copied to clipboard")),
            () => done(t("Copy failed — select the text manually"))
          );
        } else {
          done(t("Copy failed — select the text manually"));
        }
      } catch {
        done(t("Copy failed — select the text manually"));
      }
    });
    modal.querySelector<HTMLButtonElement>('[data-action="close-top"]')?.addEventListener("click", close);
    modal.querySelector<HTMLButtonElement>('[data-action="cancel"]')?.addEventListener("click", close);
    modal.querySelector<HTMLButtonElement>('[data-action="sync"]')?.addEventListener("click", (e) => {
      this.actions.onSyncNow?.();
      const btn = e.currentTarget as HTMLButtonElement;
      btn.textContent = t("Sync requested");
      setTimeout(() => {
        if (btn.isConnected) btn.textContent = t("Sync now");
      }, 1200);
    });
    modal.querySelector<HTMLButtonElement>('[data-action="pause"]')?.addEventListener("click", (e) => {
      this.actions.onToggleSyncPause?.();
      const btn = e.currentTarget as HTMLButtonElement;
      const paused = !!this.actions.isSyncPaused?.();
      btn.textContent = paused ? t("Resume sync") : t("Pause sync");
      renderStatus();
    });
    const fsBtn = modal.querySelector<HTMLButtonElement>('[data-action="fullscreen"]');
    const updateFsLabel = () => {
      if (!fsBtn || !fsBtn.isConnected) return;
      fsBtn.textContent = isFullscreen(document) ? t("Exit fullscreen") : t("Enter fullscreen");
    };
    if (fsBtn) {
      onFsChange = updateFsLabel;
      try {
        document.addEventListener("fullscreenchange", updateFsLabel);
        document.addEventListener("webkitfullscreenchange", updateFsLabel);
      } catch {
        /* ignore */
      }
    }
    fsBtn?.addEventListener("click", async (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      let ok = true;
      if (this.actions.onToggleFullscreen) {
        ok = (await this.actions.onToggleFullscreen()) !== false;
      } else if (isFullscreen(document)) {
        ok = await exitFullscreen(document);
      } else {
        ok = await enterFullscreen(document);
      }
      if (!ok && !isFullscreen(document)) {
        btn.textContent = t("Fullscreen unsupported");
        setTimeout(updateFsLabel, 1600);
        return;
      }
      updateFsLabel();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="manager"]')?.addEventListener("click", () => {
      close();
      this.actions.onReturnToManager?.();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="edit-layout"]')?.addEventListener("click", () => {
      close();
      this.actions.onEditTouchLayout?.();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="clear-storage"]')?.addEventListener("click", async () => {
      const message = t("Clear all plugin storage (localStorage/IndexedDB cloud data) for this account and game? This cannot be undone.");
      const confirm =
        this.actions.confirm ??
        ((_title: string, text: string) => Promise.resolve(typeof window !== "undefined" ? window.confirm(text) : false));
      const ok = await confirm(t("Clear plugin storage"), message, t("Confirm"), t("Cancel"), true);
      if (!ok) return;
      this.actions.onClearPluginStorage?.();
      close();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="clear-asset-cache"]')?.addEventListener("click", async () => {
      const message = t("Clear cached game assets in this browser? They will be downloaded again on next load.");
      const confirm =
        this.actions.confirm ??
        ((_title: string, text: string) => Promise.resolve(typeof window !== "undefined" ? window.confirm(text) : false));
      const ok = await confirm(t("Clear browser asset cache"), message, t("Confirm"), t("Cancel"), false);
      if (!ok) return;
      this.actions.onClearAssetCache?.();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="orientation"]')?.addEventListener("click", async (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const so: any = typeof screen !== "undefined" ? (screen as any).orientation : null;
      try {
        if (so && typeof so.lock === "function") {
          if (btn.dataset.locked === "1") {
            so.unlock?.();
            btn.dataset.locked = "0";
            btn.textContent = t("Lock landscape");
          } else {
            await so.lock("landscape");
            btn.dataset.locked = "1";
            btn.textContent = t("Unlock orientation");
          }
        } else {
          btn.textContent = t("Orientation lock unsupported");
        }
      } catch {
        btn.textContent = t("Lock failed (fullscreen required)");
      }
    });
    const confirmAction = (title: string, message: string, danger = false): Promise<boolean> => {
      if (this.actions.confirm) return this.actions.confirm(title, message, t("Confirm"), t("Cancel"), danger);
      return Promise.resolve(typeof window !== "undefined" ? window.confirm(message) : false);
    };
    modal.querySelector<HTMLButtonElement>('[data-action="reset"]')?.addEventListener("click", async () => {
      const ok = await confirmAction(t("Reset defaults"), t("Reset all settings for this game to their defaults?"), true);
      if (!ok) return;
      this.store.update({
        touch: "auto",
        layout: "default",
        touchScale: "medium",
        touchOpacity: "normal",
        touchPadMode: "buttons",
        touchFastMode: "toggle",
        touchJoystickDeadzone: "medium",
        touchJoystickSensitivity: "medium",
        touchJoystickCenter: "floating",
        touchDpadDiagonal: false,
        touchVibration: true,
        pixelated: false,
        autoFullscreen: true,
        hideStatus: false,
        hideGear: false,
        showDebugKeys: false,
        touchPadOffset: { x: 0, y: 0 },
        touchActionsOffset: { x: 0, y: 0 },
        buttonSizes: {},
        extraKeys: [],
        gamepad: true,
        gamepadDeadzone: "medium",
        gamepadVibration: true,
        keys: {},
        gamepadKeys: {},
      });
      this.onChange(this.store.prefs);
      close();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="global-defaults"]')?.addEventListener("click", async (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const ok = await confirmAction(t("Load global defaults"), t("Replace this game's settings with the saved global defaults?"));
      if (!ok) return;
      if (this.store.resetToGlobalDefaults()) {
        this.onChange(this.store.prefs);
        close();
      } else {
        btn.textContent = t("No global defaults saved");
        setTimeout(() => {
          if (btn.isConnected) btn.textContent = t("Load global defaults");
        }, 1600);
      }
    });
    const presetEl = modal.querySelector<HTMLTextAreaElement>('textarea[data-field="preset"]');
    modal.querySelector<HTMLButtonElement>('[data-action="export-preset"]')?.addEventListener("click", (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const text = serializePreset(this.store.prefs);
      if (presetEl) {
        presetEl.value = text;
        try {
          presetEl.select();
        } catch {
          /* ignore */
        }
      }
      const resetLabel = () => {
        if (btn.isConnected) btn.textContent = t("Export saved settings");
      };
      try {
        const clip = typeof navigator !== "undefined" ? (navigator as any).clipboard : null;
        if (clip && typeof clip.writeText === "function") {
          void clip.writeText(text).then(
            () => {
              btn.textContent = t("Copied to clipboard");
            },
            () => {
              btn.textContent = t("Filled text box — copy manually");
            }
          );
        } else {
          btn.textContent = t("Filled text box — copy manually");
        }
      } catch {
        btn.textContent = t("Filled text box — copy manually");
      }
      setTimeout(resetLabel, 1800);
    });
    modal.querySelector<HTMLButtonElement>('[data-action="apply-preset"]')?.addEventListener("click", (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const imported = parsePreset(presetEl ? presetEl.value : "");
      if (!imported) {
        btn.textContent = t("Invalid preset");
        setTimeout(() => {
          if (btn.isConnected) btn.textContent = t("Apply pasted settings");
        }, 1600);
        return;
      }
      this.store.update(imported);
      this.onChange(this.store.prefs);
      close();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="save"]')?.addEventListener("click", () => {
      const sel = (f: string) => modal.querySelector<HTMLSelectElement>(`select[data-field="${f}"]`)?.value;
      const touch = (sel("touch") || "auto") as TouchVisibility;
      const layout = (sel("layout") || "default") as TouchLayout;
      const touchScale = (sel("touchScale") || "medium") as TouchScale;
      const touchOpacity = (sel("touchOpacity") || "normal") as TouchOpacity;
      const touchPadMode = (sel("touchPadMode") === "joystick" ? "joystick" : "buttons") as TouchPadMode;
      const touchFastMode = (sel("touchFastMode") === "hold" ? "hold" : "toggle") as TouchFastMode;
      const joyDeadzone = sel("touchJoystickDeadzone");
      const touchJoystickDeadzone: GamepadDeadzone = joyDeadzone === "low" || joyDeadzone === "high" ? joyDeadzone : "medium";
      const joySensitivity = sel("touchJoystickSensitivity");
      const touchJoystickSensitivity: GamepadDeadzone = joySensitivity === "low" || joySensitivity === "high" ? joySensitivity : "medium";
      const touchJoystickCenter = (sel("touchJoystickCenter") === "fixed" ? "fixed" : "floating") as TouchJoystickCenter;
      const touchDpadDiagonal = !!modal.querySelector<HTMLInputElement>('input[data-field="touchDpadDiagonal"]')?.checked;
      const touchVibration = !!modal.querySelector<HTMLInputElement>('input[data-field="touchVibration"]')?.checked;
      const pixelated = !!modal.querySelector<HTMLInputElement>('input[data-field="pixelated"]')?.checked;
      const autoFullscreen = !!modal.querySelector<HTMLInputElement>('input[data-field="autoFullscreen"]')?.checked;
      const hideStatus = !!modal.querySelector<HTMLInputElement>('input[data-field="hideStatus"]')?.checked;
      const hideGear = !!modal.querySelector<HTMLInputElement>('input[data-field="hideGear"]')?.checked;
      const showDebugKeys = !!modal.querySelector<HTMLInputElement>('input[data-field="showDebugKeys"]')?.checked;
      const gamepad = !!modal.querySelector<HTMLInputElement>('input[data-field="gamepad"]')?.checked;
      const gamepadDeadzone = (sel("gamepadDeadzone") || "medium") as GamepadDeadzone;
      const gamepadVibration = !!modal.querySelector<HTMLInputElement>('input[data-field="gamepadVibration"]')?.checked;
      const nextKeys: Partial<Record<TouchButtonId, number>> = {};
      modal.querySelectorAll<HTMLSelectElement>("select[data-key]").forEach((s) => {
        const id = s.dataset.key as TouchButtonId;
        const v = Number(s.value);
        if (id && v > 0) nextKeys[id] = v;
      });
      const nextGamepadKeys: Partial<Record<GamepadAction, number>> = {};
      modal.querySelectorAll<HTMLSelectElement>("select[data-gkey]").forEach((s) => {
        const id = s.dataset.gkey as GamepadAction;
        const v = Number(s.value);
        if (!id || !(v > 0)) return;
        // Only persist gamepad actions the user actually changed (or that
        // already had an explicit override) so untouched actions keep
        // inheriting touch keys and future default fixes.
        const wasExplicit = !!(p.gamepadKeys && typeof p.gamepadKeys[id] === "number" && p.gamepadKeys[id] === v);
        if (v !== initialGkeys[id] || wasExplicit) nextGamepadKeys[id] = v;
      });
      const nextButtonSizes: Partial<Record<TouchButtonId, TouchButtonSize>> = {};
      modal.querySelectorAll<HTMLSelectElement>("select[data-btnsize]").forEach((s) => {
        const id = s.dataset.btnsize as TouchButtonId;
        const v = s.value as TouchButtonSize;
        if (id && (v === "xsmall" || v === "small" || v === "normal" || v === "large" || v === "xlarge")) {
          nextButtonSizes[id] = v;
        }
      });
      const extraText = modal.querySelector<HTMLInputElement>('input[data-field="extraKeys"]')?.value || "";
      const nextExtraKeys: ExtraTouchKey[] = [];
      for (const token of extraText.split(/[,;]+/)) {
        const part = token.trim();
        if (!part) continue;
        const m = /^(\d+)(?:\s*[:=]\s*(.+))?$/.exec(part);
        if (!m) continue;
        const code = Number(m[1]);
        if (!Number.isInteger(code) || code <= 0 || code > 255) continue;
        let labelText = (m[2] || "").trim();
        let toggle = false;
        const toggleMatch = /^(.*?)(?:\s*[:=]\s*toggle)$/i.exec(labelText);
        if (toggleMatch) {
          toggle = true;
          labelText = toggleMatch[1].trim();
        }
        const label = (labelText || `K${code}`).trim().slice(0, 8);
        nextExtraKeys.push(toggle ? { code, label, toggle: true } : { code, label });
        if (nextExtraKeys.length >= 16) break;
      }
      const next: Partial<RuntimePrefs> = {
        touch,
        layout,
        touchScale,
        touchOpacity,
        touchPadMode,
        touchFastMode,
        touchJoystickDeadzone,
        touchJoystickSensitivity,
        touchJoystickCenter,
        touchDpadDiagonal,
        touchVibration,
        pixelated,
        autoFullscreen,
        hideStatus,
        hideGear,
        showDebugKeys,
        gamepad,
        gamepadDeadzone,
        gamepadVibration,
        keys: nextKeys,
        gamepadKeys: nextGamepadKeys,
        buttonSizes: nextButtonSizes,
        extraKeys: nextExtraKeys,
      };
      this.store.update(next);
      this.onChange(this.store.prefs);
      const saveGlobal = !!modal.querySelector<HTMLInputElement>('input[data-field="saveGlobal"]')?.checked;
      if (saveGlobal) {
        void this.store.saveGlobal().then(
          (ok) => this.actions.notify?.(ok ? t("Saved global defaults") : t("Failed to save global defaults")),
          () => this.actions.notify?.(t("Failed to save global defaults"))
        );
      }
      close();
    });
  }
}
