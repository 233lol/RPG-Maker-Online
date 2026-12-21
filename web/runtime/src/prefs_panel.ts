import { DEFAULT_KEYS, PrefsStore, type GamepadDeadzone, type RuntimePrefs, type TouchButtonId, type TouchLayout, type TouchOpacity, type TouchScale, type TouchVisibility } from "./prefs";
import { KEY_OPTIONS } from "./input";
import { tr } from "./util";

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
.gear svg { width: 18px; height: 18px; display: block; }
:host([data-touch="1"]) .gear {
  top: calc(48px + env(safe-area-inset-top)); bottom: auto; right: calc(12px + env(safe-area-inset-right));
}
.backdrop {
  position: fixed; inset: 0; z-index: 2147483646; display: none; pointer-events: auto;
  align-items: center; justify-content: center; padding: 20px; background: rgba(6, 7, 12, .72);
  backdrop-filter: blur(4px); color: #e9ecf5;
}
.backdrop.show { display: flex; }
.modal {
  width: min(520px, 100%); max-height: min(86vh, 720px); overflow: auto; padding: 22px 24px 18px; border-radius: 16px;
  background: linear-gradient(180deg, #23263a, #1a1c2b); border: 1px solid rgba(255,255,255,.12);
  box-shadow: 0 24px 70px rgba(0,0,0,.5);
}
h3 { margin: 0 0 14px; font-size: 17px; font-weight: 700; color: #fff; }
.row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 8px 0; border-bottom: 1px solid rgba(255,255,255,.08); }
.row label { color: #c3c8dc; }
select {
  background: #23263a; color: #eef1ff; border: 1px solid rgba(255,255,255,.18); border-radius: 8px;
  padding: 6px 8px; font: inherit; min-width: 130px;
}
input[type=checkbox] { width: 18px; height: 18px; accent-color: #8f9bff; }
.keys { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px 14px; margin-top: 12px; }
.keys .row { border: 0; padding: 2px 0; }
.keys select { min-width: 96px; }
.tip { color: #8e95ad; font-size: 12px; margin-top: 12px; line-height: 1.55; }
.quick { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 14px; padding-top: 12px; border-top: 1px solid rgba(255,255,255,.08); }
.quick button.btn { padding: 8px 12px; font-size: 12px; }
.actions { display: flex; justify-content: flex-end; gap: 9px; margin-top: 16px; }
button.btn {
  font: 600 13px/1 inherit; color: #0e1020; padding: 10px 16px; border-radius: 9px; border: 0; cursor: pointer;
  background: #aab4ff;
}
button.btn.ghost { background: rgba(255,255,255,.1); color: #e9ecf5; }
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

export interface PrefsPanelActions {
  onSyncNow?: () => void;
  onReturnToManager?: () => void;
}

export class PrefsPanel {
  private host: HTMLElement;
  private root: ShadowRoot;
  private store: PrefsStore;
  private onChange: (prefs: RuntimePrefs) => void;
  private actions: PrefsPanelActions;
  private backdrop: HTMLElement;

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
    this.root.appendChild(gear);

    this.backdrop = document.createElement("div");
    this.backdrop.className = "backdrop";
    this.root.appendChild(this.backdrop);
    gear.addEventListener("click", () => this.open());

    if (!sharedRoot) {
      for (const ev of ["keydown", "keyup", "keypress", "mousedown", "mouseup", "click", "pointerdown", "pointerup", "touchstart", "touchend", "wheel", "contextmenu"]) {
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
    const gamepadVal = p.gamepad !== false;
    const deadzoneVal = p.gamepadDeadzone || "medium";
    const vibrationVal = p.gamepadVibration !== false;
    const keys = { ...DEFAULT_KEYS, ...(p.keys || {}) };
    const keyOptions = (selected: number) =>
      KEY_OPTIONS.map((o) => `<option value="${o.code}"${o.code === selected ? " selected" : ""}>${o.label}</option>`).join("");
    modal.innerHTML = `
      <h3>${tr("运行设置", "Runtime settings")}</h3>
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
      <div class="keys">
        ${BUTTON_LABELS.map(
          (b) => `<div class="row"><label>${tr(b.zh, b.en)}</label><select data-key="${b.id}">${keyOptions(keys[b.id])}</select></div>`,
        ).join("")}
      </div>
      <div class="tip">${tr(
        "设置会按账号与游戏保存到云端，换设备后自动恢复。按键映射仅影响运行时虚拟手柄与原生手柄，不修改游戏文件。",
        "Settings are saved per account and game in the cloud and restored on other devices. Key mappings only affect the runtime pads and never modify game files.",
      )}</div>
      <div class="quick">
        <button type="button" class="btn ghost" data-action="sync">${tr("立即同步", "Sync now")}</button>
        <button type="button" class="btn ghost" data-action="fullscreen">${document.fullscreenElement ? tr("退出全屏", "Exit fullscreen") : tr("进入全屏", "Enter fullscreen")}</button>
        <button type="button" class="btn ghost" data-action="manager">${tr("返回管理器", "Return to manager")}</button>
        <button type="button" class="btn ghost" data-action="reset">${tr("恢复默认设置", "Reset defaults")}</button>
      </div>
      <div class="actions">
        <button type="button" class="btn ghost" data-action="cancel">${tr("取消", "Cancel")}</button>
        <button type="button" class="btn" data-action="save">${tr("保存", "Save")}</button>
      </div>`;
    this.backdrop.innerHTML = "";
    this.backdrop.appendChild(modal);
    this.backdrop.classList.add("show");

    const close = () => {
      this.backdrop.classList.remove("show");
      this.backdrop.innerHTML = "";
    };
    modal.querySelector<HTMLButtonElement>('[data-action="cancel"]')?.addEventListener("click", close);
    modal.querySelector<HTMLButtonElement>('[data-action="sync"]')?.addEventListener("click", (e) => {
      this.actions.onSyncNow?.();
      const btn = e.currentTarget as HTMLButtonElement;
      btn.textContent = tr("已触发同步", "Sync requested");
      setTimeout(() => {
        if (btn.isConnected) btn.textContent = tr("立即同步", "Sync now");
      }, 1200);
    });
    modal.querySelector<HTMLButtonElement>('[data-action="fullscreen"]')?.addEventListener("click", async (e) => {
      const btn = e.currentTarget as HTMLButtonElement;
      try {
        if (document.fullscreenElement) await document.exitFullscreen?.();
        else await document.documentElement.requestFullscreen?.();
      } catch {
        /* fullscreen may be blocked by browser policy */
      }
      btn.textContent = document.fullscreenElement ? tr("退出全屏", "Exit fullscreen") : tr("进入全屏", "Enter fullscreen");
    });
    modal.querySelector<HTMLButtonElement>('[data-action="manager"]')?.addEventListener("click", () => {
      close();
      this.actions.onReturnToManager?.();
    });
    modal.querySelector<HTMLButtonElement>('[data-action="reset"]')?.addEventListener("click", () => {
      this.store.update({
        touch: "auto",
        layout: "default",
        touchScale: "medium",
        touchOpacity: "normal",
        hideStatus: false,
        gamepad: true,
        gamepadDeadzone: "medium",
        gamepadVibration: true,
        keys: {},
      });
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
      const gamepad = !!modal.querySelector<HTMLInputElement>('input[data-field="gamepad"]')?.checked;
      const gamepadDeadzone = (sel("gamepadDeadzone") || "medium") as GamepadDeadzone;
      const gamepadVibration = !!modal.querySelector<HTMLInputElement>('input[data-field="gamepadVibration"]')?.checked;
      const nextKeys: Partial<Record<TouchButtonId, number>> = {};
      modal.querySelectorAll<HTMLSelectElement>("select[data-key]").forEach((s) => {
        const id = s.dataset.key as TouchButtonId;
        const v = Number(s.value);
        if (id && v > 0) nextKeys[id] = v;
      });
      const next: Partial<RuntimePrefs> = {
        touch,
        layout,
        touchScale,
        touchOpacity,
        hideStatus,
        gamepad,
        gamepadDeadzone,
        gamepadVibration,
        keys: nextKeys,
      };
      this.store.update(next);
      this.onChange(this.store.prefs);
      close();
    });
  }
}
