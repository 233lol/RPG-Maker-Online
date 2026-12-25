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
  type TouchLayout,
  type TouchOpacity,
  type TouchScale,
  type TouchVisibility,
} from "./prefs";
import { KEY_OPTIONS } from "./input";
import { tr } from "./util";

const FOCUSABLE_SELECTOR =
  'button:not([disabled]), select:not([disabled]), input:not([disabled]), textarea:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])';

export function handlePrefsModalKeydown(
  event: KeyboardEvent,
  modal: HTMLElement,
  active: Element | null,
  onClose: () => void
): void {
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

function isDisplayFullscreen(): boolean {
  try {
    return (
      typeof window !== "undefined" && typeof window.matchMedia === "function" && window.matchMedia("(display-mode: fullscreen)").matches
    );
  } catch {
    return false;
  }
}

const CSS = `
:host {
  all: initial;
  position: fixed !important; inset: 0 !important; width: 0 !important; height: 0 !important;
  z-index: 2147483647 !important; pointer-events: none !important;
  font: 13px/1.5 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif;
}
.gear {
  position: fixed; right: calc(14px + env(safe-area-inset-right)); bottom: calc(52px + env(safe-area-inset-bottom));
  width: 38px; height: 38px; border-radius: 50%; pointer-events: auto; cursor: pointer;
  border: 1px solid rgba(255,255,255,.16); background: rgba(20, 22, 34, .72); color: #eef1ff;
  display: grid; place-items: center; box-shadow: 0 4px 16px rgba(0,0,0,.26);
  backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px); opacity: .55;
  transition: opacity .2s ease, background .2s ease; padding: 0;
}
.gear:hover { opacity: 1; background: rgba(40, 44, 68, .9); }
.gear.hidden-gear { opacity: 0; pointer-events: none; }
.gear svg { width: 18px; height: 18px; display: block; }
:host([data-touch="1"]) .gear {
  top: calc(48px + env(safe-area-inset-top)); bottom: auto; right: calc(12px + env(safe-area-inset-right));
}
.cheat-fab {
  position: fixed; right: calc(58px + env(safe-area-inset-right)); bottom: calc(52px + env(safe-area-inset-bottom));
  height: 38px; padding: 0 12px; border-radius: 999px; pointer-events: auto; cursor: pointer;
  border: 1px solid rgba(255,255,255,.18); background: rgba(103, 88, 224, .78); color: #fff;
  display: flex; align-items: center; gap: 5px;
  font: 600 12px/1 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif;
  box-shadow: 0 4px 16px rgba(0,0,0,.28); backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px);
  opacity: .82; transition: opacity .2s ease, background .2s ease, transform .05s ease;
}
.cheat-fab:hover { opacity: 1; background: rgba(120, 104, 244, .94); }
.cheat-fab:active { transform: translateY(1px); }
.cheat-fab svg { width: 15px; height: 15px; display: block; flex: none; }
:host([data-touch="1"]) .cheat-fab {
  top: calc(48px + env(safe-area-inset-top)); bottom: auto; right: calc(58px + env(safe-area-inset-right));
}
.backdrop {
  position: fixed; inset: 0; z-index: 2147483646; display: none; pointer-events: auto;
  align-items: center; justify-content: center; padding: 20px; background: rgba(6, 7, 12, .72);
  backdrop-filter: blur(4px); color: #e9ecf5;
}
.backdrop.show { display: flex; }
.modal {
  width: min(560px, 100%); max-height: min(86vh, 720px); overflow: auto; padding: 22px 24px 18px; border-radius: 16px;
  background: linear-gradient(180deg, #23263a, #1a1c2b); border: 1px solid rgba(255,255,255,.12);
  box-shadow: 0 24px 70px rgba(0,0,0,.5);
}
.modal-head {
  position: sticky;
  top: -22px;
  z-index: 2;
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin: -22px -24px 14px;
  padding: 16px 18px 0 24px;
  background: #23263a;
  border-bottom: 1px solid rgba(255,255,255,.08);
}
.modal-title-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.modal-head h3 { margin: 0; font-size: 17px; font-weight: 700; color: #fff; }
.tabs {
  display: flex; gap: 4px; overflow-x: auto; scrollbar-width: none; margin: 0 -2px; padding: 0 2px 9px;
}
.tabs::-webkit-scrollbar { display: none; }
.tab {
  flex: none; padding: 7px 12px; border-radius: 8px; border: 1px solid transparent;
  background: transparent; color: #a9b0c9; font: 600 12.5px/1 "Microsoft YaHei", system-ui, sans-serif;
  cursor: pointer; white-space: nowrap;
}
.tab:hover { color: #fff; background: rgba(255,255,255,.06); }
.tab.active { color: #fff; background: rgba(143,155,255,.18); border-color: rgba(143,155,255,.5); }
.panel[hidden] { display: none; }
.panel > .section-title:first-child { margin-top: 0; padding-top: 0; border-top: 0; }
.modal-close {
  flex: none; width: 30px; height: 30px; padding: 0; border-radius: 8px;
  border: 1px solid rgba(255,255,255,.14); background: rgba(255,255,255,.06);
  color: #dfe3f5; font: 400 20px/1 system-ui, sans-serif; cursor: pointer;
  display: grid; place-items: center;
}
.modal-close:hover { background: rgba(255,255,255,.12); color: #fff; }
.row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 8px 0; border-bottom: 1px solid rgba(255,255,255,.08); }
.row label { color: #c3c8dc; }
select {
  background: #23263a; color: #eef1ff; border: 1px solid rgba(255,255,255,.18); border-radius: 8px;
  padding: 6px 8px; font: inherit; min-width: 130px;
}
input[type=checkbox] { width: 18px; height: 18px; accent-color: #8f9bff; }
input[type=text] {
  background: #23263a; color: #eef1ff; border: 1px solid rgba(255,255,255,.18); border-radius: 8px;
  padding: 6px 8px; font: inherit; min-width: 140px;
}
textarea[data-field=preset] {
  width: 100%; min-height: 64px; resize: vertical; box-sizing: border-box;
  background: #191b29; color: #eef1ff; border: 1px solid rgba(255,255,255,.18); border-radius: 8px;
  padding: 8px; font: 12px/1.45 ui-monospace, SFMono-Regular, Consolas, monospace;
}
.preset-actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
.keys { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px 14px; margin-top: 12px; }
.keys .row { border: 0; padding: 2px 0; }
.keys select { min-width: 96px; }
.tip { color: #8e95ad; font-size: 12px; margin-top: 12px; line-height: 1.55; }
.section-title { margin: 16px 0 6px; padding-top: 12px; border-top: 1px solid rgba(255,255,255,.08); color: #dfe3f5; font-weight: 700; font-size: 13px; }
.status { margin-top: 12px; padding: 10px 12px; border-radius: 9px; background: rgba(255,255,255,.05); color: #c3c8dc; font-size: 12px; line-height: 1.6; white-space: pre-line; }
.pending { margin-top: 8px; display: flex; flex-direction: column; gap: 6px; }
.pending .pending-row { display: flex; align-items: center; justify-content: space-between; gap: 10px; font-size: 12px; color: #c3c8dc; }
.pending button { font: 600 11px/1 inherit; padding: 5px 9px; border-radius: 7px; border: 1px solid rgba(255,255,255,.16); background: rgba(255,255,255,.08); color: #e9ecf5; cursor: pointer; }
.quick { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 10px; }
.quick button.btn { padding: 8px 12px; font-size: 12px; }
.actions { display: flex; justify-content: flex-end; gap: 9px; margin-top: 16px; }
button.btn {
  font: 600 13px/1 inherit; color: #0e1020; padding: 10px 16px; border-radius: 9px; border: 0; cursor: pointer;
  background: #aab4ff;
}
button.btn.ghost { background: rgba(255,255,255,.1); color: #e9ecf5; }
button:focus-visible, select:focus-visible, input:focus-visible, textarea:focus-visible {
  outline: 2px solid #aab4ff; outline-offset: 2px;
}
@media (pointer: coarse) {
  .gear { width: 44px; height: 44px; }
  .gear svg { width: 20px; height: 20px; }
  .cheat-fab { min-height: 44px; padding: 0 14px; }
  .modal-close { width: 44px; height: 44px; }
  .tab { min-height: 44px; padding: 8px 14px; display: inline-flex; align-items: center; }
  .quick button.btn, .preset-actions button.btn, .actions button.btn, .pending button {
    min-height: 44px; padding: 10px 14px; display: inline-flex; align-items: center; justify-content: center;
  }
  select, input[type=text] { min-height: 44px; }
  input[type=checkbox] { width: 22px; height: 22px; }
}
@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after {
    animation-duration: .01ms !important;
    animation-iteration-count: 1 !important;
    transition-duration: .01ms !important;
  }
}
`;

const BUTTON_LABELS: { id: TouchButtonId; zh: string; en: string }[] = [
  { id: "up", zh: "方向：上", en: "D-pad up" },
  { id: "down", zh: "方向：下", en: "D-pad down" },
  { id: "left", zh: "方向：左", en: "D-pad left" },
  { id: "right", zh: "方向：右", en: "D-pad right" },
  { id: "a", zh: "A 确认", en: "A Confirm" },
  { id: "b", zh: "B 取消", en: "B Cancel" },
  { id: "menu", zh: "菜单", en: "Menu" },
  { id: "fast", zh: "加速", en: "Fast" },
];

const GAMEPAD_KEY_LABELS: { id: GamepadAction; zh: string; en: string }[] = [
  { id: "a", zh: "手柄 A", en: "Gamepad A" },
  { id: "b", zh: "手柄 B", en: "Gamepad B" },
  { id: "fast", zh: "手柄 X", en: "Gamepad X" },
  { id: "menu", zh: "手柄 Start", en: "Gamepad Start" },
  { id: "up", zh: "手柄上", en: "Gamepad Up" },
  { id: "down", zh: "手柄下", en: "Gamepad Down" },
  { id: "left", zh: "手柄左", en: "Gamepad Left" },
  { id: "right", zh: "手柄右", en: "Gamepad Right" },
  { id: "shoulderL", zh: "左肩键 LB", en: "Left shoulder LB" },
  { id: "shoulderR", zh: "右肩键 RB", en: "Right shoulder RB" },
  { id: "triggerL", zh: "左扳机 LT", en: "Left trigger LT" },
  { id: "triggerR", zh: "右扳机 RT", en: "Right trigger RT" },
  { id: "back", zh: "返回键 Back/Y", en: "Back/Y button" },
  { id: "stickL", zh: "左摇杆按下 L3", en: "Left stick L3" },
  { id: "stickR", zh: "右摇杆按下 R3", en: "Right stick R3" },
];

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
  onToggleSyncPause?: () => void;
  isSyncPaused?: () => boolean;
  onCancelPendingFile?: (name: string) => void;
  onOpenCheat?: () => void;
  getStatus?: () => RuntimeStatusSnapshot;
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
    style.textContent = CSS;
    this.root.appendChild(style);

    const gear = document.createElement("button");
    gear.type = "button";
    gear.className = "gear";
    gear.title = tr("运行设置", "Runtime settings");
    gear.setAttribute("aria-label", tr("运行设置", "Runtime settings"));
    gear.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M19.4 13a7.8 7.8 0 0 0 0-2l2-1.5-2-3.4-2.4 1a7.6 7.6 0 0 0-1.7-1L15 3.5h-4l-.3 2.6a7.6 7.6 0 0 0-1.7 1l-2.4-1-2 3.4 2 1.5a7.8 7.8 0 0 0 0 2l-2 1.5 2 3.4 2.4-1a7.6 7.6 0 0 0 1.7 1l.3 2.6h4l.3-2.6a7.6 7.6 0 0 0 1.7-1l2.4 1 2-3.4-2-1.5ZM13 15.5a3.5 3.5 0 1 1 0-7 3.5 3.5 0 0 1 0 7Z" fill="currentColor"/></svg>`;
    this.gear = gear;
    this.root.appendChild(gear);

    if (this.actions.onOpenCheat) {
      const cheatBtn = document.createElement("button");
      cheatBtn.type = "button";
      cheatBtn.className = "cheat-fab";
      cheatBtn.title = tr("打开作弊菜单", "Open cheat menu");
      cheatBtn.setAttribute("aria-label", tr("打开作弊菜单", "Open cheat menu"));
      cheatBtn.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7.5 5.5 9 2l1.5 3.5L14 7l-3.5 1.5L9 12 7.5 8.5 4 7l3.5-1.5ZM16 12l1 2.5 2.5 1-2.5 1L16 19l-1-2.5-2.5-1 2.5-1L16 12ZM15.5 3l.8 1.7L18 5.5l-1.7.8L15.5 8l-.8-1.7L13 5.5l1.7-.8L15.5 3Z" fill="currentColor"/></svg><span>${tr("作弊", "Cheat")}</span>`;
      cheatBtn.style.display = "none";
      cheatBtn.addEventListener("click", () => this.actions.onOpenCheat?.());
      this.cheatBtn = cheatBtn;
      this.root.appendChild(cheatBtn);
    }

    this.backdrop = document.createElement("div");
    this.backdrop.className = "backdrop";
    this.backdrop.setAttribute("role", "dialog");
    this.backdrop.setAttribute("aria-modal", "true");
    this.backdrop.setAttribute("aria-label", tr("运行设置", "Runtime settings"));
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
      window.setInterval(() => this.reattach(), 1500);
      this.reattach();
    }
  }

  setTouchVisible(visible: boolean) {
    this.host.dataset.touch = visible ? "1" : "0";
  }

  setGearVisible(visible: boolean) {
    this.gearHidden = !visible;
    this.gear.classList.toggle("hidden-gear", !visible);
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

  reattach() {
    const target = (document.fullscreenElement as HTMLElement | null) || document.body || document.documentElement;
    if (target && this.host.parentElement !== target) target.appendChild(this.host);
  }

  private open() {
    const p = this.store.prefs;
    const modal = document.createElement("div");
    modal.className = "modal";
    const touchVal = p.touch || "auto";
    const layoutVal = p.layout || "default";
    const scaleVal = p.touchScale || "medium";
    const opacityVal = p.touchOpacity || "normal";
    const hideStatusVal = !!p.hideStatus;
    const hideGearVal = !!p.hideGear;
    const debugKeysVal = !!p.showDebugKeys;
    const gamepadVal = p.gamepad !== false;
    const deadzoneVal = p.gamepadDeadzone || "medium";
    const vibrationVal = p.gamepadVibration !== false;
    const keys = { ...DEFAULT_KEYS, ...(p.keys || {}) };
    const buttonSizes = p.buttonSizes || {};
    const extraKeysText = (p.extraKeys || []).map((k) => `${k.code}:${k.label}`).join(", ");
    const gkeys: Record<GamepadAction, number> = { ...DEFAULT_GAMEPAD_KEYS };
    for (const id of Object.keys(DEFAULT_GAMEPAD_KEYS) as GamepadAction[]) {
      if ((id as string) in keys) gkeys[id] = (keys as any)[id];
      if (p.gamepadKeys && typeof p.gamepadKeys[id] === "number") gkeys[id] = p.gamepadKeys[id]!;
    }
    // Installed PWAs launched in display-mode: fullscreen are already
    // immersive; requesting DOM fullscreen there would trigger the browser's
    // native fullscreen toast/UI again, so hide the in-game fullscreen toggle.
    const displayFullscreen = isDisplayFullscreen();
    const keyOptions = (selected: number) =>
      KEY_OPTIONS.map((o) => `<option value="${o.code}"${o.code === selected ? " selected" : ""}>${o.label}</option>`).join("");
    modal.innerHTML = `
      <div class="modal-head">
        <div class="modal-title-row">
          <h3>${tr("运行设置", "Runtime settings")}</h3>
          <button type="button" class="modal-close" data-action="close-top" aria-label="${tr("关闭", "Close")}" title="${tr("关闭", "Close")}">×</button>
        </div>
        <div class="tabs" role="tablist" aria-label="${tr("设置分类", "Settings categories")}">
          <button type="button" class="tab active" role="tab" data-tab="general" aria-controls="tab-panel-general" aria-selected="true">${tr("常规", "General")}</button>
          <button type="button" class="tab" role="tab" data-tab="touch" aria-controls="tab-panel-touch" aria-selected="false" tabindex="-1">${tr("触屏按键", "Touch keys")}</button>
          <button type="button" class="tab" role="tab" data-tab="gamepad" aria-controls="tab-panel-gamepad" aria-selected="false" tabindex="-1">${tr("手柄", "Gamepad")}</button>
          <button type="button" class="tab" role="tab" data-tab="sync" aria-controls="tab-panel-sync" aria-selected="false" tabindex="-1">${tr("同步与配置", "Sync & config")}</button>
        </div>
      </div>
      <div class="panel" id="tab-panel-general" data-panel="general" role="tabpanel">
      <div class="row"><label>${tr("触屏手柄", "Touch controls")}</label>
        <select data-field="touch">
          <option value="auto"${touchVal === "auto" ? " selected" : ""}>${tr("自动", "Auto")}</option>
          <option value="on"${touchVal === "on" ? " selected" : ""}>${tr("始终显示", "Always on")}</option>
          <option value="off"${touchVal === "off" ? " selected" : ""}>${tr("隐藏", "Hidden")}</option>
        </select>
      </div>
      <div class="row"><label>${tr("手柄布局", "Pad layout")}</label>
        <select data-field="layout">
          <option value="default"${layoutVal === "default" ? " selected" : ""}>${tr("方向键在左", "D-pad left")}</option>
          <option value="left"${layoutVal === "left" ? " selected" : ""}>${tr("方向键在右（左手布局）", "D-pad right (left-handed)")}</option>
        </select>
      </div>
      <div class="row"><label>${tr("触屏按键大小", "Touch control size")}</label>
        <select data-field="touchScale">
          <option value="small"${scaleVal === "small" ? " selected" : ""}>${tr("小", "Small")}</option>
          <option value="medium"${scaleVal === "medium" ? " selected" : ""}>${tr("中", "Medium")}</option>
          <option value="large"${scaleVal === "large" ? " selected" : ""}>${tr("大", "Large")}</option>
        </select>
      </div>
      <div class="row"><label>${tr("触屏按键透明度", "Touch control opacity")}</label>
        <select data-field="touchOpacity">
          <option value="low"${opacityVal === "low" ? " selected" : ""}>${tr("低", "Low")}</option>
          <option value="normal"${opacityVal === "normal" ? " selected" : ""}>${tr("中", "Normal")}</option>
          <option value="high"${opacityVal === "high" ? " selected" : ""}>${tr("高", "High")}</option>
        </select>
      </div>
      <div class="row"><label>${tr("隐藏同步状态条", "Hide sync status pill")}</label>
        <input type="checkbox" data-field="hideStatus"${hideStatusVal ? " checked" : ""} />
      </div>
      <div class="row"><label>${tr("隐藏设置按钮（沉浸模式）", "Hide settings gear (immersive)")}</label>
        <input type="checkbox" data-field="hideGear"${hideGearVal ? " checked" : ""} />
      </div>
      <div class="row"><label>${tr("显示 F5/F8 调试键", "Show F5/F8 debug keys")}</label>
        <input type="checkbox" data-field="showDebugKeys"${debugKeysVal ? " checked" : ""} />
      </div>
      <div class="row"><label>${tr("保存时同时设为所有游戏默认", "Also save as default for all games")}</label>
        <input type="checkbox" data-field="saveGlobal" />
      </div>
      </div>
      <div class="panel" id="tab-panel-touch" data-panel="touch" role="tabpanel" hidden>
      <div class="section-title">${tr("触屏按键映射", "Touch key mapping")}</div>
      <div class="keys">
        ${BUTTON_LABELS.map(
          (b) => `<div class="row"><label>${tr(b.zh, b.en)}</label><select data-key="${b.id}">${keyOptions(keys[b.id])}</select></div>`
        ).join("")}
      </div>
      <div class="section-title">${tr("触屏单键大小", "Touch button sizes")}</div>
      <div class="keys">
        ${BUTTON_LABELS.map((b) => {
          const val = buttonSizes[b.id] || "normal";
          return `<div class="row"><label>${tr(b.zh, b.en)}</label><select data-btnsize="${b.id}">
            <option value="xsmall"${val === "xsmall" ? " selected" : ""}>${tr("特小", "XS")}</option>
            <option value="small"${val === "small" ? " selected" : ""}>${tr("小", "Small")}</option>
            <option value="normal"${val === "normal" ? " selected" : ""}>${tr("中", "Normal")}</option>
            <option value="large"${val === "large" ? " selected" : ""}>${tr("大", "Large")}</option>
            <option value="xlarge"${val === "xlarge" ? " selected" : ""}>${tr("特大", "XL")}</option>
          </select></div>`;
        }).join("")}
      </div>
      <div class="row"><label>${tr("自定义额外按键（键码:标签，逗号分隔）", "Custom extra keys (code:label, comma separated)")}</label>
        <input type="text" data-field="extraKeys" value="${extraKeysText.replace(/"/g, "&quot;")}" placeholder="117:F6, 118:F7" />
      </div>
      </div>
      <div class="panel" id="tab-panel-gamepad" data-panel="gamepad" role="tabpanel" hidden>
      <div class="row"><label>${tr("原生手柄（Gamepad API）", "Native gamepad (Gamepad API)")}</label>
        <input type="checkbox" data-field="gamepad"${gamepadVal ? " checked" : ""} />
      </div>
      <div class="row"><label>${tr("手柄摇杆死区", "Gamepad stick deadzone")}</label>
        <select data-field="gamepadDeadzone">
          <option value="low"${deadzoneVal === "low" ? " selected" : ""}>${tr("小（更灵敏）", "Small (more sensitive)")}</option>
          <option value="medium"${deadzoneVal === "medium" ? " selected" : ""}>${tr("中", "Medium")}</option>
          <option value="high"${deadzoneVal === "high" ? " selected" : ""}>${tr("大（防漂移）", "Large (less drift)")}</option>
        </select>
      </div>
      <div class="row"><label>${tr("手柄震动反馈", "Gamepad vibration")}</label>
        <input type="checkbox" data-field="gamepadVibration"${vibrationVal ? " checked" : ""} />
      </div>
      <div class="section-title">${tr("原生手柄映射（可覆盖触屏键位）", "Native gamepad mapping (overrides touch keys)")}</div>
      <div class="keys">
        ${GAMEPAD_KEY_LABELS.map(
          (b) => `<div class="row"><label>${tr(b.zh, b.en)}</label><select data-gkey="${b.id}">${keyOptions(gkeys[b.id])}</select></div>`
        ).join("")}
      </div>
      </div>
      <div class="panel" id="tab-panel-sync" data-panel="sync" role="tabpanel" hidden>
      <div class="status" data-field="status">${tr("正在读取运行状态…", "Loading runtime status…")}</div>
      <div class="pending" data-field="pending"></div>
      <div class="section-title">${tr("同步与画面", "Sync and display")}</div>
      <div class="quick">
        <button type="button" class="btn ghost" data-action="sync">${tr("立即同步", "Sync now")}</button>
        <button type="button" class="btn ghost" data-action="pause">${this.actions.isSyncPaused?.() ? tr("继续同步", "Resume sync") : tr("暂停同步", "Pause sync")}</button>
        <button type="button" class="btn ghost" data-action="edit-layout">${tr("调整触屏布局", "Move touch controls")}</button>
        <button type="button" class="btn ghost" data-action="orientation">${tr("锁定横屏", "Lock landscape")}</button>
        ${displayFullscreen ? "" : `<button type="button" class="btn ghost" data-action="fullscreen">${document.fullscreenElement ? tr("退出全屏", "Exit fullscreen") : tr("进入全屏", "Enter fullscreen")}</button>`}
        <button type="button" class="btn ghost" data-action="manager">${tr("返回管理器", "Return to manager")}</button>
      </div>
      <div class="section-title">${tr("配置导入/导出", "Import / export settings")}</div>
      <textarea data-field="preset" rows="3" placeholder="${tr(
        "点击“导出已保存配置”生成文本，或粘贴配置后点击“应用粘贴的配置”（仅覆盖配置中出现的字段）",
        "Click Export saved settings to generate text, or paste a preset and click Apply (only fields present in the preset are overwritten)"
      )}"></textarea>
      <div class="preset-actions">
        <button type="button" class="btn ghost" data-action="export-preset">${tr("导出已保存配置", "Export saved settings")}</button>
        <button type="button" class="btn ghost" data-action="apply-preset">${tr("应用粘贴的配置", "Apply pasted settings")}</button>
      </div>
      <div class="section-title">${tr("默认与清理", "Defaults and cleanup")}</div>
      <div class="quick">
        <button type="button" class="btn ghost" data-action="global-defaults">${tr("载入全局默认", "Load global defaults")}</button>
        <button type="button" class="btn ghost" data-action="reset">${tr("恢复默认设置", "Reset defaults")}</button>
        <button type="button" class="btn ghost" data-action="clear-storage">${tr("清除插件存储", "Clear plugin storage")}</button>
      </div>
      <div class="tip">${tr(
        "设置会按账号与游戏保存到云端，换设备后自动恢复。按键映射仅影响运行时虚拟手柄与原生手柄，不修改游戏文件。",
        "Settings are saved per account and game in the cloud and restored on other devices. Key mappings only affect the runtime pads and never modify game files."
      )}</div>
      </div>
      <div class="actions">
        <button type="button" class="btn ghost" data-action="cancel">${tr("取消", "Cancel")}</button>
        <button type="button" class="btn" data-action="save">${tr("保存", "Save")}</button>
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
    try {
      modal.querySelector<HTMLButtonElement>('[data-action="close-top"]')?.focus({ preventScroll: true });
    } catch {
      /* ignore */
    }

    let keyTarget: EventTarget | null = null;
    let onModalKeydown: ((e: Event) => void) | null = null;
    const close = () => {
      if (keyTarget && onModalKeydown) {
        try {
          keyTarget.removeEventListener("keydown", onModalKeydown, true);
        } catch {
          /* ignore */
        }
      }
      if (this.statusTimer !== null) {
        clearInterval(this.statusTimer);
        this.statusTimer = null;
      }
      this.backdrop.classList.remove("show");
      this.backdrop.innerHTML = "";
      try {
        this.gear?.focus({ preventScroll: true });
      } catch {
        /* ignore */
      }
    };
    keyTarget = typeof window !== "undefined" ? window : typeof document !== "undefined" ? document : null;
    onModalKeydown = (e: Event) => {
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
    const renderStatus = () => {
      if (!statusEl || !this.actions.getStatus) return;
      try {
        const s = this.actions.getStatus();
        statusEl.textContent = `${tr("存档同步", "Save sync")}: ${s.sync}\n${tr("插件存储", "Plugin storage")}: ${s.storage}\n${tr("手柄", "Gamepads")}: ${s.gamepads}`;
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
              btn.textContent = tr("取消", "Cancel");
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
    modal.querySelector<HTMLButtonElement>('[data-action="close-top"]')?.addEventListener("click", close);
    modal.querySelector<HTMLButtonElement>('[data-action="cancel"]')?.addEventListener("click", close);
    modal.querySelector<HTMLButtonElement>('[data-action="sync"]')?.addEventListener("click", (e) => {
      this.actions.onSyncNow?.();
      const btn = e.currentTarget as HTMLButtonElement;
      btn.textContent = tr("已触发同步", "Sync requested");
      setTimeout(() => {
        if (btn.isConnected) btn.textContent = tr("立即同步", "Sync now");
      }, 1200);
    });
    modal.querySelector<HTMLButtonElement>('[data-action="pause"]')?.addEventListener("click", (e) => {
      this.actions.onToggleSyncPause?.();
      const btn = e.currentTarget as HTMLButtonElement;
      const paused = !!this.actions.isSyncPaused?.();
      btn.textContent = paused ? tr("继续同步", "Resume sync") : tr("暂停同步", "Pause sync");
      renderStatus();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="fullscreen"]')?.addEventListener("click", async (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const docEl: any = document.documentElement;
      const docAny: any = document;
      try {
        if (document.fullscreenElement || docAny.webkitFullscreenElement) {
          await (document.exitFullscreen?.() || docAny.webkitExitFullscreen?.());
        } else if (docEl.requestFullscreen) {
          await docEl.requestFullscreen();
        } else if (docEl.webkitRequestFullscreen) {
          docEl.webkitRequestFullscreen();
        } else {
          btn.textContent = tr("当前浏览器不支持全屏", "Fullscreen unsupported");
          return;
        }
      } catch {
        /* fullscreen may be blocked by browser policy */
      }
      const full = !!(document.fullscreenElement || docAny.webkitFullscreenElement);
      btn.textContent = full ? tr("退出全屏", "Exit fullscreen") : tr("进入全屏", "Enter fullscreen");
    });
    modal.querySelector<HTMLButtonElement>('[data-action="manager"]')?.addEventListener("click", () => {
      close();
      this.actions.onReturnToManager?.();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="edit-layout"]')?.addEventListener("click", () => {
      close();
      this.actions.onEditTouchLayout?.();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="clear-storage"]')?.addEventListener("click", () => {
      if (
        !window.confirm(
          tr(
            "确定清除该游戏在当前账号下的全部插件存储（localStorage/IndexedDB 云端数据）吗？此操作不可撤销。",
            "Clear all plugin storage (localStorage/IndexedDB cloud data) for this account and game? This cannot be undone."
          )
        )
      )
        return;
      this.actions.onClearPluginStorage?.();
      close();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="orientation"]')?.addEventListener("click", async (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const so: any = typeof screen !== "undefined" ? (screen as any).orientation : null;
      try {
        if (so && typeof so.lock === "function") {
          if (btn.dataset.locked === "1") {
            so.unlock?.();
            btn.dataset.locked = "0";
            btn.textContent = tr("锁定横屏", "Lock landscape");
          } else {
            await so.lock("landscape");
            btn.dataset.locked = "1";
            btn.textContent = tr("解除方向锁定", "Unlock orientation");
          }
        } else {
          btn.textContent = tr("当前浏览器不支持方向锁定", "Orientation lock unsupported");
        }
      } catch {
        btn.textContent = tr("方向锁定失败（需全屏）", "Lock failed (fullscreen required)");
      }
    });
    modal.querySelector<HTMLButtonElement>('[data-action="reset"]')?.addEventListener("click", () => {
      this.store.update({
        touch: "auto",
        layout: "default",
        touchScale: "medium",
        touchOpacity: "normal",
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
    modal.querySelector<HTMLButtonElement>('[data-action="global-defaults"]')?.addEventListener("click", (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      if (this.store.resetToGlobalDefaults()) {
        this.onChange(this.store.prefs);
        close();
      } else {
        btn.textContent = tr("尚未设置全局默认", "No global defaults saved");
        setTimeout(() => {
          if (btn.isConnected) btn.textContent = tr("载入全局默认", "Load global defaults");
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
        if (btn.isConnected) btn.textContent = tr("导出已保存配置", "Export saved settings");
      };
      try {
        const clip = typeof navigator !== "undefined" ? (navigator as any).clipboard : null;
        if (clip && typeof clip.writeText === "function") {
          void clip.writeText(text).then(
            () => {
              btn.textContent = tr("已复制到剪贴板", "Copied to clipboard");
            },
            () => {
              btn.textContent = tr("已填入文本框，请手动复制", "Filled text box — copy manually");
            }
          );
        } else {
          btn.textContent = tr("已填入文本框，请手动复制", "Filled text box — copy manually");
        }
      } catch {
        btn.textContent = tr("已填入文本框，请手动复制", "Filled text box — copy manually");
      }
      setTimeout(resetLabel, 1800);
    });
    modal.querySelector<HTMLButtonElement>('[data-action="apply-preset"]')?.addEventListener("click", (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      const imported = parsePreset(presetEl ? presetEl.value : "");
      if (!imported) {
        btn.textContent = tr("配置格式无效", "Invalid preset");
        setTimeout(() => {
          if (btn.isConnected) btn.textContent = tr("应用粘贴的配置", "Apply pasted settings");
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
        if (id && v > 0) nextGamepadKeys[id] = v;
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
        const label = (m[2] || `K${code}`).trim().slice(0, 8);
        nextExtraKeys.push({ code, label });
        if (nextExtraKeys.length >= 16) break;
      }
      const next: Partial<RuntimePrefs> = {
        touch,
        layout,
        touchScale,
        touchOpacity,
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
      if (saveGlobal) void this.store.saveGlobal();
      close();
    });
  }
}
