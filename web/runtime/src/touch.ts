import { t } from "./i18n";
import { dispatchKey } from "./input";
import {
  DEFAULT_KEYS,
  type ExtraTouchKey,
  type PointOffset,
  type TouchButtonId,
  type TouchButtonSize,
  type TouchLayout,
  type TouchOpacity,
  type TouchPadMode,
  type TouchScale,
  type TouchVisibility,
} from "./prefs";

// On-screen gamepad for tablets and other touch devices. Buttons synthesize the
// keyboard events that RPG Maker's Input module already listens for.

const STORAGE_KEY = "__rmo_touch_controls__";

const CSS = `
.rmo-touch, .rmo-touch * { box-sizing: border-box; -webkit-tap-highlight-color: transparent; }
.rmo-touch {
  position: fixed; inset: 0; z-index: 2147483640; pointer-events: none; user-select: none; -webkit-user-select: none;
  font: 600 12px/1 "Microsoft YaHei UI", "Microsoft YaHei", system-ui, -apple-system, sans-serif;
  -webkit-user-select: none; -webkit-touch-callout: none;
  --rmo-touch-base: 1;
  --rmo-touch-opacity: .82;
}
.rmo-touch.scale-small { --rmo-touch-base: .82; }
.rmo-touch.scale-large { --rmo-touch-base: 1.18; }
.rmo-touch.opacity-low { --rmo-touch-opacity: .55; }
.rmo-touch.opacity-high { --rmo-touch-opacity: 1; }
.rmo-touch.hidden { display: none; }
.rmo-touch.layout-left .pad { left: auto; right: calc(16px + env(safe-area-inset-right)); transform-origin: right bottom; }
.rmo-touch.layout-left .actions { right: auto; left: calc(16px + env(safe-area-inset-left)); transform-origin: left bottom; }
.rmo-touch .pad {
  position: fixed; left: calc(16px + env(safe-area-inset-left));
  bottom: calc(16px + env(safe-area-inset-bottom));
  width: 162px; height: 162px; pointer-events: none;
  transform: translate(var(--rmo-tx, 0px), var(--rmo-ty, 0px)) scale(var(--rmo-touch-base)); transform-origin: left bottom;
}
.rmo-touch .actions {
  position: fixed; right: calc(16px + env(safe-area-inset-right));
  bottom: calc(16px + env(safe-area-inset-bottom));
  width: 196px; height: 156px; pointer-events: none;
  transform: translate(var(--rmo-tx, 0px), var(--rmo-ty, 0px)) scale(var(--rmo-touch-base)); transform-origin: right bottom;
}
.rmo-touch .debug {
  position: fixed; left: calc(12px + env(safe-area-inset-left)); top: calc(12px + env(safe-area-inset-top));
  display: flex; flex-wrap: wrap; gap: 8px; pointer-events: none; max-width: 60vw;
}
.rmo-touch .debug.hidden { display: none; }
.rmo-touch .debug:not(.show-debug) .debug-key { display: none; }
.rmo-touch .debug .tbtn { position: static; min-width: 44px; padding: 0 8px; height: 34px; border-radius: 12px; font-size: 12px; }
.rmo-touch.editing .pad, .rmo-touch.editing .actions {
  pointer-events: auto; touch-action: none; cursor: move;
  outline: 2px dashed rgba(180, 200, 255, .75); outline-offset: 4px; border-radius: 16px;
}
.rmo-touch.editing .pad .tbtn, .rmo-touch.editing .actions .tbtn { pointer-events: none; }
.rmo-touch .edit-bar {
  display: none; position: fixed; left: 50%; top: calc(12px + env(safe-area-inset-top)); transform: translateX(-50%);
  z-index: 2147483646; pointer-events: auto; align-items: center; justify-content: center; gap: 8px; flex-wrap: wrap;
  max-width: calc(100vw - 24px); padding: 6px 8px; border-radius: 18px;
  border: 1px solid rgba(255,255,255,.2); background: rgba(20, 22, 34, .86); color: #eef1ff;
  box-shadow: 0 8px 24px rgba(0,0,0,.32); backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px);
  font: 500 12px/1.3 "Microsoft YaHei UI", "Microsoft YaHei", system-ui, sans-serif;
}
.rmo-touch.editing .edit-bar { display: flex; }
.rmo-touch .edit-bar-hint { padding: 0 4px; color: rgba(238, 241, 255, .82); }
.rmo-touch .edit-done, .rmo-touch .edit-reset {
  pointer-events: auto; padding: 8px 14px; border-radius: 999px;
  border: 1px solid rgba(255,255,255,.24); background: rgba(255,255,255,.1); color: #fff;
  font: 600 12.5px/1 "Microsoft YaHei UI", system-ui, sans-serif; cursor: pointer;
}
.rmo-touch .edit-done {
  border-color: rgba(255,255,255,.45); background: rgba(110, 126, 255, .9);
  box-shadow: 0 6px 20px rgba(0,0,0,.3);
}
.rmo-touch .tbtn {
  position: absolute; display: flex; flex-direction: column; align-items: center; justify-content: center;
  gap: 2px; margin: 0; padding: 0; pointer-events: auto; touch-action: none; cursor: pointer;
  color: rgba(255, 255, 255, .9); background: rgba(17, 20, 34, .42);
  border: 1px solid rgba(255, 255, 255, .24); box-shadow: 0 5px 18px rgba(0, 0, 0, .22);
  backdrop-filter: blur(6px); -webkit-backdrop-filter: blur(6px);
  font: 700 17px/1 "Microsoft YaHei UI", system-ui, sans-serif;
  opacity: var(--rmo-touch-opacity);
  transform: scale(var(--rmo-btn-scale, 1)); transform-origin: center;
  transition: background .08s ease, border-color .08s ease, transform .08s ease, opacity .12s ease;
  outline: none; -webkit-appearance: none; appearance: none;
}
.rmo-touch .tbtn svg { width: 22px; height: 22px; display: block; opacity: .92; }
.rmo-touch .tbtn small { font-size: 9.5px; font-weight: 600; opacity: .62; letter-spacing: .5px; }
.rmo-touch .tbtn.pressed {
  background: rgba(127, 143, 255, .58); border-color: rgba(200, 208, 255, .9);
  transform: scale(calc(var(--rmo-btn-scale, 1) * .94)); color: #fff;
}
.rmo-touch .pad .tbtn { width: 54px; height: 54px; border-radius: 16px; }
.rmo-touch .pad .up { left: 54px; top: 0; }
.rmo-touch .pad .left { left: 0; top: 54px; }
.rmo-touch .pad .right { left: 108px; top: 54px; }
.rmo-touch .pad .down { left: 54px; top: 108px; }
.rmo-touch .pad::after {
  content: ""; position: absolute; left: 72px; top: 72px; width: 18px; height: 18px;
  border-radius: 6px; background: rgba(17, 20, 34, .38); border: 1px solid rgba(255, 255, 255, .14);
}
.rmo-touch .stick { display: none; position: absolute; inset: 0; pointer-events: none; }
.rmo-touch .stick-knob {
  position: absolute; left: 50%; top: 50%; width: 64px; height: 64px; margin: -32px 0 0 -32px;
  border-radius: 50%; background: rgba(127, 143, 255, .35); border: 1px solid rgba(200, 208, 255, .55);
  box-shadow: 0 4px 14px rgba(0, 0, 0, .25); transition: transform .06s ease;
}
.rmo-touch.joystick .pad {
  pointer-events: auto; touch-action: none; border-radius: 50%;
  background: radial-gradient(circle, rgba(127, 143, 255, .14) 0, rgba(17, 20, 34, .32) 68%);
  border: 1px solid rgba(255, 255, 255, .2); opacity: var(--rmo-touch-opacity);
}
.rmo-touch.joystick .pad .tbtn { display: none; }
.rmo-touch.joystick .pad::after { display: none; }
.rmo-touch.joystick .stick { display: block; }
.rmo-touch .actions .a {
  right: 0; bottom: 10px; width: 68px; height: 68px; border-radius: 50%; font-size: 20px;
  background: rgba(127, 143, 255, .3); border-color: rgba(178, 190, 255, .5);
}
.rmo-touch .actions .b { right: 80px; bottom: 48px; width: 58px; height: 58px; border-radius: 50%; font-size: 17px; }
.rmo-touch .actions .shift { right: 6px; bottom: 92px; width: 58px; height: 40px; border-radius: 14px; font-size: 12.5px; }
.rmo-touch .actions .menu { right: 140px; bottom: 6px; width: 48px; height: 40px; border-radius: 14px; font-size: 17px; }
.rmo-touch .rotate-hint {
  display: none; position: fixed; top: calc(10px + env(safe-area-inset-top)); left: 50%; transform: translateX(-50%);
  padding: 6px 12px; border-radius: 999px; white-space: nowrap; pointer-events: none;
  background: rgba(17, 20, 34, .62); border: 1px solid rgba(255, 255, 255, .14);
  color: rgba(255, 255, 255, .82); font-size: 11.5px; font-weight: 500;
  backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px);
}
@media (orientation: portrait) and (max-width: 820px) {
  .rmo-touch .rotate-hint { display: block; }
}
@media (max-width: 640px), (max-height: 440px) {
  .rmo-touch .pad, .rmo-touch .actions { transform: translate(var(--rmo-tx, 0px), var(--rmo-ty, 0px)) scale(calc(var(--rmo-touch-base) * .86)); }
}
.rmo-touch-toggle {
  position: fixed; left: 50%; transform: translateX(-50%);
  bottom: calc(8px + env(safe-area-inset-bottom)); z-index: 2147483645;
  display: inline-flex; align-items: center; gap: 5px; padding: 6px 11px;
  border-radius: 999px; border: 1px solid rgba(255, 255, 255, .16);
  background: rgba(17, 20, 34, .55); color: rgba(255, 255, 255, .88);
  font: 600 11.5px/1 "Microsoft YaHei UI", "Microsoft YaHei", system-ui, sans-serif;
  pointer-events: auto; cursor: pointer; touch-action: manipulation;
  backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px);
  box-shadow: 0 4px 16px rgba(0, 0, 0, .22); opacity: .55;
  transition: opacity .15s ease, background .15s ease;
  -webkit-tap-highlight-color: transparent; user-select: none; -webkit-user-select: none;
}
.rmo-touch-toggle:active { background: rgba(127, 143, 255, .35); }
.rmo-touch-toggle:hover, .rmo-touch-toggle.on { opacity: .95; }
.rmo-touch-toggle.opacity-low { opacity: .3; }
.rmo-touch-toggle.opacity-high { opacity: .85; }
.rmo-touch-toggle.scale-small { font-size: 10px; padding: 4px 8px; }
.rmo-touch-toggle.scale-large { font-size: 13px; padding: 8px 14px; }
.rmo-touch-toggle svg { width: 14px; height: 14px; display: block; }
.rmo-touch .tbtn:focus-visible, .rmo-touch .edit-done:focus-visible, .rmo-touch-toggle:focus-visible {
  outline: 2px solid #aab4ff; outline-offset: 2px;
}
@media (pointer: coarse) {
  .rmo-touch-toggle { min-height: 44px; padding: 10px 16px; }
  .rmo-touch .edit-done { min-height: 44px; padding: 10px 18px; }
  .rmo-touch .edit-reset { min-height: 44px; padding: 10px 16px; }
  .rmo-touch .debug .tbtn { min-height: 44px; }
}
@media (prefers-reduced-motion: reduce) {
  .rmo-touch *, .rmo-touch *::before, .rmo-touch *::after {
    animation-duration: .01ms !important;
    animation-iteration-count: 1 !important;
    transition-duration: .01ms !important;
  }
}
`;

function readStored(): string | null {
  try {
    return localStorage.getItem(STORAGE_KEY);
  } catch {
    return null;
  }
}

function writeStored(value: boolean) {
  try {
    localStorage.setItem(STORAGE_KEY, value ? "1" : "0");
  } catch {
    /* ignore */
  }
}

export function joystickDirectionIds(dx: number, dy: number, radius: number): TouchButtonId[] {
  const r = Number(radius) > 0 ? Number(radius) : 72;
  const nx = Number(dx) / r;
  const ny = Number(dy) / r;
  const mag = Math.hypot(nx, ny);
  if (!Number.isFinite(mag) || mag < 0.28) return [];
  const ax = Math.abs(nx) / mag;
  const ay = Math.abs(ny) / mag;
  const ids: TouchButtonId[] = [];
  if (ay > 0.38) ids.push(ny < 0 ? "up" : "down");
  if (ax > 0.38) ids.push(nx < 0 ? "left" : "right");
  return ids;
}

export class TouchControls {
  private root: ShadowRoot;
  private layer: HTMLDivElement;
  private toggleBtn: HTMLButtonElement;
  private supported: boolean;
  private visible = false;
  private pointers = new Map<number, { btn: HTMLButtonElement; kc: number }>();
  private keyCounts = new Map<number, number>();
  private onVisibility: (visible: boolean) => void;
  private preference: TouchVisibility = "auto";
  private defaultVisible = false;
  private autoDefaultVisible = false;
  private activeDragEnd: (() => void) | null = null;
  private padEl: HTMLElement;
  private actionsEl: HTMLElement;
  private debugEl: HTMLElement;
  private doneBtn: HTMLButtonElement;
  private resetBtn: HTMLButtonElement;
  private editMode = false;
  private padOffset: PointOffset = { x: 0, y: 0 };
  private actionsOffset: PointOffset = { x: 0, y: 0 };
  private showDebug = false;
  private extraKeys: ExtraTouchKey[] = [];
  private buttonSizes: Partial<Record<TouchButtonId, TouchButtonSize>> = {};
  private vibration = true;
  private keyMap: Record<TouchButtonId, number> = { ...DEFAULT_KEYS };
  private joystickMode = false;
  private stickKnob: HTMLElement | null = null;
  private stickPointer: number | null = null;
  private stickKeys = new Set<number>();
  private stickCenter = { x: 0, y: 0, radius: 72 };
  onToggle?: (visible: boolean) => void;
  onOffsetsChange?: (pad: PointOffset, actions: PointOffset) => void;

  constructor(root: ShadowRoot, onVisibility: (visible: boolean) => void) {
    this.root = root;
    this.onVisibility = onVisibility;

    const coarse = typeof window.matchMedia === "function" && window.matchMedia("(pointer: coarse)").matches;
    const anyCoarse = typeof window.matchMedia === "function" && window.matchMedia("(any-pointer: coarse)").matches;
    const maxTouch = navigator.maxTouchPoints || 0;
    const hasHover = typeof window.matchMedia === "function" && window.matchMedia("(hover: hover)").matches;
    this.supported = coarse || anyCoarse || maxTouch > 0 || "ontouchstart" in window;

    const style = document.createElement("style");
    style.textContent = CSS;
    root.appendChild(style);

    this.layer = document.createElement("div");
    this.layer.className = "rmo-touch hidden";
    this.layer.setAttribute("aria-label", t("Touch game controls"));
    this.layer.innerHTML = `
      <div class="pad" role="group" aria-label="${t("D-pad")}">
        <button type="button" tabindex="-1" class="tbtn up" data-btn="up" data-key="38" aria-label="${t("Up")}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 6l7 8h-4v4H9v-4H5l7-8Z" fill="currentColor"/></svg>
        </button>
        <button type="button" tabindex="-1" class="tbtn left" data-btn="left" data-key="37" aria-label="${t("Left")}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 12l8-7v4h4v6h-4v4l-8-7Z" fill="currentColor"/></svg>
        </button>
        <button type="button" tabindex="-1" class="tbtn right" data-btn="right" data-key="39" aria-label="${t("Right")}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M18 12l-8 7v-4H6V9h4V5l8 7Z" fill="currentColor"/></svg>
        </button>
        <button type="button" tabindex="-1" class="tbtn down" data-btn="down" data-key="40" aria-label="${t("Down")}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 18l-7-8h4V6h6v4h4l-7 8Z" fill="currentColor"/></svg>
        </button>
        <div class="stick" aria-hidden="true"><div class="stick-knob"></div></div>
      </div>
      <div class="actions" role="group" aria-label="${t("Action buttons")}">
        <button type="button" tabindex="-1" class="tbtn menu" data-btn="menu" data-key="27" aria-label="${t("Menu")}">≡<small>${t("Menu")}</small></button>
        <button type="button" tabindex="-1" class="tbtn shift" data-btn="fast" data-key="16" aria-label="${t("Fast")}">${t("Fast")}<small>${t("Hold")}</small></button>
        <button type="button" tabindex="-1" class="tbtn b" data-btn="b" data-key="88" aria-label="${t("Cancel")}">B<small>${t("Cancel")}</small></button>
        <button type="button" tabindex="-1" class="tbtn a" data-btn="a" data-key="90" aria-label="${t("Confirm")}">A<small>${t("Confirm")}</small></button>
      </div>
      <div class="debug hidden">
        <button type="button" tabindex="-1" class="tbtn debug-key" data-btn="f5" data-key="116" aria-label="F5">F5</button>
        <button type="button" tabindex="-1" class="tbtn debug-key" data-btn="f8" data-key="119" aria-label="F8">F8</button>
      </div>
      <div class="edit-bar">
        <span class="edit-bar-hint">${t("Drag the D-pad/action groups to reposition, then tap Done")}</span>
        <button type="button" tabindex="-1" class="edit-reset" aria-label="${t("Reset layout")}">${t("Reset layout")}</button>
        <button type="button" tabindex="-1" class="edit-done" aria-label="${t("Done editing layout")}">${t("Done")}</button>
      </div>
      <div class="rotate-hint">${t("Landscape mode works best")}</div>
    `;
    root.appendChild(this.layer);
    this.padEl = this.layer.querySelector(".pad") as HTMLElement;
    this.stickKnob = this.layer.querySelector(".stick-knob") as HTMLElement | null;
    this.padEl.addEventListener("pointerdown", (e) => this.onStickDown(e as PointerEvent));
    this.padEl.addEventListener("pointermove", (e) => this.onStickMove(e as PointerEvent));
    this.padEl.addEventListener("pointerup", (e) => this.onStickEnd(e as PointerEvent));
    this.padEl.addEventListener("pointercancel", (e) => this.onStickEnd(e as PointerEvent));
    this.padEl.addEventListener("lostpointercapture", (e) => this.onStickEnd(e as PointerEvent));
    this.actionsEl = this.layer.querySelector(".actions") as HTMLElement;
    this.debugEl = this.layer.querySelector(".debug") as HTMLElement;
    this.doneBtn = this.layer.querySelector(".edit-done") as HTMLButtonElement;
    this.doneBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      this.setEditMode(false);
    });
    this.resetBtn = this.layer.querySelector(".edit-reset") as HTMLButtonElement;
    this.resetBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      this.resetOffsets();
    });
    this.setupGroupDrag(this.padEl, "pad");
    this.setupGroupDrag(this.actionsEl, "actions");
    window.addEventListener(
      "keydown",
      (e) => {
        if (e.key !== "Escape" || !this.editMode) return;
        e.preventDefault();
        e.stopPropagation();
        this.setEditMode(false);
      },
      true
    );
    const onWindowPointerEnd = (e: PointerEvent) => {
      if (e && this.pointers.has(e.pointerId)) this.release(e);
      if (this.stickPointer !== null && e && e.pointerId === this.stickPointer) this.onStickEnd(e);
    };
    window.addEventListener("pointerup", onWindowPointerEnd, true);
    window.addEventListener("pointercancel", onWindowPointerEnd, true);

    this.toggleBtn = document.createElement("button");
    this.toggleBtn.type = "button";
    this.toggleBtn.className = "rmo-touch-toggle";
    this.toggleBtn.setAttribute("aria-label", t("Show or hide touch controls"));
    this.toggleBtn.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7.2 7.5h9.6a4.2 4.2 0 0 1 4.1 3.4l.7 4.1a2.8 2.8 0 0 1-4.9 2.2l-1.1-1.2H8.4l-1.1 1.2a2.8 2.8 0 0 1-4.9-2.2l.7-4.1a4.2 4.2 0 0 1 4.1-3.4Zm.3 3v1.6H5.9v1.7h1.6v1.6h1.7v-1.6h1.6v-1.7H9.2V10.5H7.5Zm8.5.2a1 1 0 1 0 0 2 1 1 0 0 0 0-2Zm-2.2 2.4a1 1 0 1 0 0 2 1 1 0 0 0 0-2Z" fill="currentColor"/></svg><span>${t("Pad")}</span>`;
    root.appendChild(this.toggleBtn);

    if (!this.supported) {
      this.layer.remove();
      this.toggleBtn.remove();
      this.onVisibility(false);
      return;
    }

    const saved = readStored();
    // Default: show on devices whose primary pointer is touch. Touchscreen
    // laptops keep the controls hidden but can enable them with the toggle.
    this.autoDefaultVisible = coarse || (anyCoarse && !hasHover);
    this.defaultVisible = saved === "1" ? true : saved === "0" ? false : this.autoDefaultVisible;
    this.visible = this.defaultVisible;
    this.apply();
    this.toggleBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const next = !this.visible;
      this.setVisible(next, true);
      this.onToggle?.(next);
    });

    this.layer.querySelectorAll<HTMLButtonElement>("[data-key]").forEach((btn) => this.wireTouchButton(btn));

    window.addEventListener("blur", () => this.releaseAll());
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) this.releaseAll();
    });
  }

  get isShown(): boolean {
    return this.visible;
  }

  applyPreference(mode: TouchVisibility) {
    this.preference = mode;
    if (!this.supported) return;
    if (this.editMode) {
      // Keep the controls and the Done button visible until editing ends.
      if (!this.visible) this.setVisible(true, false, true);
      return;
    }
    if (mode === "on") this.setVisible(true, false, true);
    else if (mode === "off") this.setVisible(false, false, true);
    else {
      const saved = readStored();
      this.defaultVisible = saved === "1" ? true : saved === "0" ? false : this.autoDefaultVisible;
      this.setVisible(this.defaultVisible, false, true);
    }
  }

  applyLayout(layout: TouchLayout) {
    this.layer.classList.toggle("layout-left", layout === "left");
  }

  applyPadMode(mode: TouchPadMode) {
    this.joystickMode = mode === "joystick";
    this.layer.classList.toggle("joystick", this.joystickMode);
    if (!this.joystickMode) this.resetStick();
  }

  applyScale(scale: TouchScale) {
    this.layer.classList.toggle("scale-small", scale === "small");
    this.layer.classList.toggle("scale-large", scale === "large");
    if (this.toggleBtn) {
      this.toggleBtn.classList.toggle("scale-small", scale === "small");
      this.toggleBtn.classList.toggle("scale-large", scale === "large");
    }
  }

  applyVibration(enabled: boolean) {
    this.vibration = enabled !== false;
  }

  applyOpacity(opacity: TouchOpacity) {
    this.layer.classList.toggle("opacity-low", opacity === "low");
    this.layer.classList.toggle("opacity-high", opacity === "high");
    if (this.toggleBtn) {
      this.toggleBtn.classList.toggle("opacity-low", opacity === "low");
      this.toggleBtn.classList.toggle("opacity-high", opacity === "high");
    }
  }

  private wireTouchButton(btn: HTMLButtonElement) {
    btn.addEventListener("pointerdown", (e) => this.press(btn, e));
    btn.addEventListener("pointerup", (e) => this.release(e));
    btn.addEventListener("pointercancel", (e) => this.release(e));
    btn.addEventListener("lostpointercapture", (e) => this.release(e));
    btn.addEventListener("contextmenu", (e) => e.preventDefault());
  }

  private updateDebugVisibility() {
    if (!this.debugEl) return;
    this.debugEl.classList.toggle("show-debug", this.showDebug);
    this.debugEl.classList.toggle("hidden", !(this.showDebug || this.extraKeys.length > 0));
  }

  applyShowDebug(show: boolean) {
    this.showDebug = !!show;
    this.updateDebugVisibility();
  }

  applyExtraKeys(keys: ExtraTouchKey[]) {
    this.extraKeys = Array.isArray(keys) ? keys.slice(0, 16) : [];
    if (!this.debugEl) return;
    this.debugEl.querySelectorAll(".extra-key").forEach((el) => {
      this.releasePointersFor(el as HTMLButtonElement);
      el.remove();
    });
    for (const key of this.extraKeys) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.tabIndex = -1;
      btn.className = "tbtn extra-key";
      btn.dataset.btn = "extra_" + key.code;
      btn.dataset.key = String(key.code);
      btn.textContent = key.label || `K${key.code}`;
      btn.setAttribute("aria-label", key.label || `K${key.code}`);
      this.wireTouchButton(btn);
      this.debugEl.appendChild(btn);
    }
    this.applyButtonSizes(this.buttonSizes);
    this.updateDebugVisibility();
  }

  applyButtonSizes(sizes?: Partial<Record<TouchButtonId, TouchButtonSize>>) {
    this.buttonSizes = { ...(sizes || {}) };
    const scaleMap: Record<TouchButtonSize, number> = {
      xsmall: 0.65,
      small: 0.78,
      normal: 1,
      large: 1.22,
      xlarge: 1.4,
    };
    this.layer.querySelectorAll<HTMLButtonElement>("[data-btn]").forEach((btn) => {
      const id = btn.dataset.btn as TouchButtonId;
      if (id && id in DEFAULT_KEYS) {
        const size = this.buttonSizes[id] || "normal";
        btn.style.setProperty("--rmo-btn-scale", String(scaleMap[size] || 1));
      } else {
        btn.style.removeProperty("--rmo-btn-scale");
      }
    });
  }

  applyOffsets(pad?: PointOffset, actions?: PointOffset) {
    if (pad) this.padOffset = { x: Math.round(Number(pad.x) || 0), y: Math.round(Number(pad.y) || 0) };
    if (actions) this.actionsOffset = { x: Math.round(Number(actions.x) || 0), y: Math.round(Number(actions.y) || 0) };
    this.applyOffsetToEl(this.padEl, this.padOffset.x, this.padOffset.y);
    this.applyOffsetToEl(this.actionsEl, this.actionsOffset.x, this.actionsOffset.y);
  }

  private applyOffsetToEl(el: HTMLElement | null, x: number, y: number) {
    if (!el) return;
    el.style.setProperty("--rmo-tx", `${x}px`);
    el.style.setProperty("--rmo-ty", `${y}px`);
  }

  private resetOffsets() {
    this.applyOffsets({ x: 0, y: 0 }, { x: 0, y: 0 });
    this.onOffsetsChange?.({ x: 0, y: 0 }, { x: 0, y: 0 });
  }

  private clampDragOffset(delta: number, start: number, end: number, viewport: number): number {
    if (!(viewport > 0) || !(end > start)) return delta;
    const margin = 4;
    const minDelta = margin - start;
    const maxDelta = viewport - margin - end;
    if (minDelta <= maxDelta) return Math.min(Math.max(delta, minDelta), maxDelta);
    // Larger than the viewport: center it.
    return Math.round((viewport - (end - start)) / 2 - start);
  }

  private setupGroupDrag(el: HTMLElement, kind: "pad" | "actions") {
    if (!el) return;
    el.addEventListener("pointerdown", (e) => {
      if (!this.editMode) return;
      e.preventDefault();
      e.stopPropagation();
      if (this.activeDragEnd) {
        const previous = this.activeDragEnd;
        this.activeDragEnd = null;
        previous();
      }
      const startX = e.clientX;
      const startY = e.clientY;
      const orig = kind === "pad" ? { ...this.padOffset } : { ...this.actionsOffset };
      const rect = typeof el.getBoundingClientRect === "function" ? el.getBoundingClientRect() : null;
      const vw = typeof window !== "undefined" ? window.innerWidth || document.documentElement?.clientWidth || 0 : 0;
      const vh = typeof window !== "undefined" ? window.innerHeight || document.documentElement?.clientHeight || 0 : 0;
      let active = true;
      const move = (ev: PointerEvent) => {
        if (!active || !this.editMode) return;
        let dx = Math.round(ev.clientX - startX);
        let dy = Math.round(ev.clientY - startY);
        if (rect && rect.width > 0 && rect.height > 0 && (vw > 0 || vh > 0)) {
          dx = this.clampDragOffset(dx, rect.left, rect.right, vw);
          dy = this.clampDragOffset(dy, rect.top, rect.bottom, vh);
        } else {
          dx = Math.max(-3000, Math.min(3000, dx));
          dy = Math.max(-3000, Math.min(3000, dy));
        }
        const nx = orig.x + dx;
        const ny = orig.y + dy;
        if (kind === "pad") this.padOffset = { x: nx, y: ny };
        else this.actionsOffset = { x: nx, y: ny };
        this.applyOffsetToEl(el, nx, ny);
      };
      const finish = (commit: boolean) => {
        if (!active) return;
        active = false;
        target.removeEventListener("pointermove", move);
        target.removeEventListener("pointerup", onUp);
        target.removeEventListener("pointercancel", onCancel);
        try {
          el.releasePointerCapture?.(e.pointerId);
        } catch {
          /* ignore */
        }
        if (this.activeDragEnd === endDrag) this.activeDragEnd = null;
        if (commit) this.onOffsetsChange?.({ ...this.padOffset }, { ...this.actionsOffset });
      };
      const onUp = () => finish(true);
      const onCancel = () => finish(false);
      const endDrag = () => finish(true);
      const target: any = typeof window !== "undefined" && typeof window.addEventListener === "function" ? window : el;
      try {
        el.setPointerCapture(e.pointerId);
      } catch {
        /* ignore */
      }
      this.activeDragEnd = endDrag;
      target.addEventListener("pointermove", move);
      target.addEventListener("pointerup", onUp);
      target.addEventListener("pointercancel", onCancel);
    });
  }

  setEditMode(editing: boolean) {
    if (!this.supported || this.editMode === editing) return;
    if (!editing && this.activeDragEnd) {
      const end = this.activeDragEnd;
      this.activeDragEnd = null;
      end();
    }
    this.editMode = editing;
    this.releaseAll();
    if (editing && !this.visible) this.setVisible(true, false);
    this.layer.classList.toggle("editing", editing);
    if (!editing) this.applyPreference(this.preference);
  }

  beginEdit() {
    this.setEditMode(true);
  }

  get isEditing(): boolean {
    return this.editMode;
  }

  applyKeyMap(keys?: Partial<Record<TouchButtonId, number>>) {
    const merged: Record<TouchButtonId, number> = { ...DEFAULT_KEYS, ...(keys || {}) };
    this.keyMap = merged;
    this.layer.querySelectorAll<HTMLButtonElement>("[data-btn]").forEach((btn) => {
      const id = btn.dataset.btn as TouchButtonId;
      if (id && merged[id]) btn.dataset.key = String(merged[id]);
    });
  }

  private setVisible(visible: boolean, persist: boolean, fromPrefs = false) {
    if (!visible && this.editMode) return;
    if (this.visible === visible) return;
    this.visible = visible;
    if (!visible) this.releaseAll();
    if (persist && !fromPrefs) writeStored(visible);
    this.apply();
  }

  private apply() {
    this.layer.classList.toggle("hidden", !this.visible);
    this.toggleBtn.classList.toggle("on", this.visible);
    this.onVisibility(this.visible);
  }

  private press(btn: HTMLButtonElement, e: PointerEvent) {
    e.preventDefault();
    e.stopPropagation();
    if (this.pointers.has(e.pointerId)) return;
    const kc = Number(btn.dataset.key);
    if (!kc) return;
    try {
      btn.setPointerCapture(e.pointerId);
    } catch {
      /* ignore */
    }
    this.pointers.set(e.pointerId, { btn, kc });
    const count = this.keyCounts.get(kc) || 0;
    if (count === 0) this.vibrate();
    this.keyCounts.set(kc, count + 1);
    btn.classList.add("pressed");
    if (count === 0) dispatchKey("keydown", kc);
  }

  private release(e: PointerEvent) {
    const rec = this.pointers.get(e.pointerId);
    if (!rec) return;
    e.preventDefault();
    e.stopPropagation();
    this.pointers.delete(e.pointerId);
    try {
      rec.btn.releasePointerCapture?.(e.pointerId);
    } catch {
      /* ignore */
    }
    let stillOnButton = false;
    for (const other of this.pointers.values()) {
      if (other.btn === rec.btn) {
        stillOnButton = true;
        break;
      }
    }
    if (!stillOnButton) rec.btn.classList.remove("pressed");
    this.releaseKey(rec.kc);
  }

  private releasePointersFor(btn: HTMLButtonElement) {
    for (const [id, rec] of Array.from(this.pointers)) {
      if (rec.btn !== btn) continue;
      this.pointers.delete(id);
      try {
        btn.releasePointerCapture?.(id);
      } catch {
        /* ignore */
      }
      btn.classList.remove("pressed");
      this.releaseKey(rec.kc);
    }
  }

  private vibrate() {
    if (!this.vibration) return;
    try {
      const nav: any = typeof navigator !== "undefined" ? navigator : null;
      if (nav && typeof nav.vibrate === "function") nav.vibrate(10);
    } catch {
      /* unsupported or blocked by the browser */
    }
  }

  private onStickDown(e: PointerEvent) {
    if (!this.joystickMode || this.editMode || !this.visible) return;
    if (this.stickPointer !== null) return;
    e.preventDefault();
    e.stopPropagation();
    const rect = typeof this.padEl.getBoundingClientRect === "function" ? this.padEl.getBoundingClientRect() : null;
    if (rect && rect.width > 0 && rect.height > 0) {
      this.stickCenter = {
        x: rect.left + rect.width / 2,
        y: rect.top + rect.height / 2,
        radius: Math.min(rect.width, rect.height) / 2,
      };
    } else {
      this.stickCenter = { x: e.clientX, y: e.clientY, radius: 72 };
    }
    this.stickPointer = e.pointerId;
    try {
      this.padEl.setPointerCapture?.(e.pointerId);
    } catch {
      /* ignore */
    }
    this.updateStick(e);
  }

  private onStickMove(e: PointerEvent) {
    if (this.stickPointer === null || e.pointerId !== this.stickPointer) return;
    e.preventDefault();
    e.stopPropagation();
    this.updateStick(e);
  }

  private onStickEnd(e: PointerEvent) {
    if (this.stickPointer === null || e.pointerId !== this.stickPointer) return;
    try {
      this.padEl.releasePointerCapture?.(e.pointerId);
    } catch {
      /* ignore */
    }
    this.resetStick();
  }

  private updateStick(e: PointerEvent) {
    const dx = e.clientX - this.stickCenter.x;
    const dy = e.clientY - this.stickCenter.y;
    const radius = this.stickCenter.radius > 0 ? this.stickCenter.radius : 72;
    const mag = Math.hypot(dx, dy);
    const maxOffset = radius * 0.72;
    const scale = mag > maxOffset && mag > 0 ? maxOffset / mag : 1;
    if (this.stickKnob) {
      this.stickKnob.style.transform = `translate(${Math.round(dx * scale)}px, ${Math.round(dy * scale)}px)`;
    }
    const ids = joystickDirectionIds(dx, dy, radius);
    const keys = ids.map((id) => this.keyMap[id] || DEFAULT_KEYS[id]);
    this.setStickKeys(keys);
  }

  private setStickKeys(keys: number[]) {
    const next = new Set(keys);
    for (const kc of this.stickKeys) {
      if (!next.has(kc)) this.releaseKey(kc);
    }
    for (const kc of next) {
      if (!this.stickKeys.has(kc)) this.acquireKey(kc);
    }
    this.stickKeys = next;
  }

  private acquireKey(kc: number) {
    const count = this.keyCounts.get(kc) || 0;
    this.keyCounts.set(kc, count + 1);
    if (count === 0) dispatchKey("keydown", kc);
  }

  private releaseKey(kc: number) {
    const count = (this.keyCounts.get(kc) || 1) - 1;
    if (count <= 0) {
      this.keyCounts.delete(kc);
      dispatchKey("keyup", kc);
    } else {
      this.keyCounts.set(kc, count);
    }
  }

  private resetStick() {
    if (this.stickPointer !== null) {
      try {
        this.padEl.releasePointerCapture?.(this.stickPointer);
      } catch {
        /* ignore */
      }
    }
    this.stickPointer = null;
    if (this.stickKeys.size) this.setStickKeys([]);
    if (this.stickKnob) this.stickKnob.style.transform = "translate(0px, 0px)";
  }

  private releaseAll() {
    const keys = new Set(this.keyCounts.keys());
    for (const [id, rec] of Array.from(this.pointers)) {
      this.pointers.delete(id);
      try {
        rec.btn.releasePointerCapture?.(id);
      } catch {
        /* ignore */
      }
      rec.btn.classList.remove("pressed");
    }
    if (this.stickPointer !== null) {
      try {
        this.padEl.releasePointerCapture?.(this.stickPointer);
      } catch {
        /* ignore */
      }
    }
    this.stickPointer = null;
    this.stickKeys.clear();
    if (this.stickKnob) this.stickKnob.style.transform = "translate(0px, 0px)";
    this.keyCounts.clear();
    for (const kc of keys) dispatchKey("keyup", kc);
  }
}
