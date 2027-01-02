import { Syncer, SyncSnapshot } from "./sync";
import { TouchControls } from "./touch";
import { t } from "./i18n";
import { utf8Decode } from "./util";

const CSS = `
:host {
  all: initial;
  /* Some game plugins walk document.body/html children and reset inline z-index;
     !important here keeps the runtime overlay above the game canvas. */
  position: fixed !important; inset: 0 !important; width: 0 !important; height: 0 !important;
  z-index: 2147483647 !important; pointer-events: none !important;
}
* { box-sizing: border-box; }
.pill {
  position: fixed; right: calc(14px + env(safe-area-inset-right)); bottom: calc(12px + env(safe-area-inset-bottom)); z-index: 2147483647;
  display: flex; align-items: center; gap: 7px;
  padding: 6px 11px; border-radius: 999px;
  font: 500 12px/1.2 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif;
  color: #eef1ff; background: rgba(20, 22, 34, .82); border: 1px solid rgba(255,255,255,.14);
  box-shadow: 0 4px 18px rgba(0,0,0,.28); backdrop-filter: blur(8px);
  cursor: pointer; user-select: none; max-width: min(320px, calc(100vw - 28px)); white-space: nowrap;
  transition: opacity .25s ease, background .2s ease, border-color .2s ease;
}
.pill .label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.live { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
.pill:hover { opacity: 1 !important; }
:host([data-touch="1"]) .pill {
  top: calc(10px + env(safe-area-inset-top)); bottom: auto; right: calc(12px + env(safe-area-inset-right));
}
.pill .dot { width: 8px; height: 8px; border-radius: 50%; background: #7ee2a8; flex: none; box-shadow: 0 0 8px rgba(126,226,168,.6); }
.pill[data-state="synced"] { opacity: .5; }
.pill[data-state="syncing"] .dot { background: #ffd166; box-shadow: 0 0 8px rgba(255,209,102,.7); animation: pulse 1.1s infinite ease-in-out; }
.pill[data-state="error"] { opacity: 1; border-color: rgba(255,120,120,.55); background: rgba(64,22,26,.9); }
.pill[data-state="error"] .dot { background: #ff7b7b; box-shadow: 0 0 8px rgba(255,123,123,.7); }
.pill[data-state="conflict"] { opacity: 1; border-color: rgba(255,190,90,.65); background: rgba(66,44,12,.92); }
.pill[data-state="conflict"] .dot { background: #ffbe5a; box-shadow: 0 0 8px rgba(255,190,90,.7); }
.pill[data-state="auth"] { opacity: 1; border-color: rgba(255,120,120,.55); background: rgba(64,22,26,.92); }
.pill[data-state="auth"] .dot { background: #ff7b7b; }
.pill[data-state="paused"] { opacity: 1; border-color: rgba(180,190,230,.45); background: rgba(34,38,58,.94); }
.pill[data-state="paused"] .dot { background: #b4bef0; box-shadow: none; }
.pill[data-state="offline"] { opacity: 1; border-color: rgba(180,190,230,.45); background: rgba(34,38,58,.94); }
.pill[data-state="offline"] .dot { background: #b4bef0; box-shadow: none; }
@keyframes pulse { 0%,100% { opacity: 1; } 50% { opacity: .35; } }
.backdrop {
  position: fixed; inset: 0; z-index: 2147483646; display: none; pointer-events: auto;
  align-items: center; justify-content: center; padding: 20px;
  background: rgba(6, 7, 12, .72); backdrop-filter: blur(4px);
  font: 14px/1.65 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif; color: #e9ecf5;
}
.backdrop.show { display: flex; }
.modal {
  width: min(480px, 100%); padding: 24px 26px 20px; border-radius: 16px;
  background: linear-gradient(180deg, #23263a, #1a1c2b); border: 1px solid rgba(255,255,255,.12);
  box-shadow: 0 24px 70px rgba(0,0,0,.5);
}
.modal h3 { margin: 0 0 10px; font-size: 18px; font-weight: 700; color: #fff; }
.modal p { margin: 0 0 10px; color: #c3c8dc; }
.modal code {
  display: inline-block; margin: 2px 0 12px; padding: 3px 8px; border-radius: 6px;
  background: rgba(255,255,255,.08); color: #ffd58a; font: 12px/1.4 ui-monospace, Consolas, monospace;
  word-break: break-all;
}
.actions { display: flex; flex-wrap: wrap; gap: 9px; margin-top: 16px; }
.actions-danger { margin-top: 10px; padding-top: 10px; border-top: 1px solid rgba(255,255,255,.1); }
.modal button, .choice-actions button {
  font: 600 13px/1 "Microsoft YaHei", system-ui, sans-serif; color: #0e1020;
  padding: 10px 14px; border-radius: 9px; border: 0; cursor: pointer;
  background: #aab4ff; transition: filter .15s ease, transform .05s ease;
}
.modal button:hover, .choice-actions button:hover { filter: brightness(1.08); }
.modal button:active, .choice-actions button:active { transform: translateY(1px); }
.modal button.ghost, .choice-actions button.ghost { background: rgba(255,255,255,.1); color: #e9ecf5; }
.modal button.danger, .choice-actions button.danger { background: #ff8d8d; color: #2a0d10; }
.modal button:disabled { opacity: .4; cursor: not-allowed; }
.hint { font-size: 12px; color: #8e95ad; margin-top: 12px; }
.diff {
  margin-top: 10px; padding: 10px 12px; max-height: 200px; overflow: auto; border-radius: 9px;
  background: rgba(255,255,255,.05); border: 1px solid rgba(255,255,255,.08);
  font: 11.5px/1.45 ui-monospace, Consolas, monospace; white-space: pre-wrap; word-break: break-all; color: #c3c8dc;
}
.diff .add { color: #8fe3a5; }
.diff .del { color: #ff9b9b; }
.diff .ctx { color: #8e95ad; }
.notice {
  position: fixed; left: 50%; bottom: calc(74px + env(safe-area-inset-bottom)); transform: translateX(-50%);
  max-width: min(420px, calc(100vw - 32px)); padding: 8px 14px; border-radius: 10px;
  background: rgba(30, 34, 52, .92); border: 1px solid rgba(255, 190, 90, .5); color: #f4f1e8;
  font-size: 12px; line-height: 1.5; text-align: center; pointer-events: none;
  box-shadow: 0 8px 26px rgba(0,0,0,.35); opacity: 0; transition: opacity .2s ease;
  z-index: 2147483647;
}
.notice.show { opacity: 1; }
.audio-hint {
  position: fixed; left: 50%; top: calc(16px + env(safe-area-inset-top)); transform: translateX(-50%);
  padding: 7px 14px; border-radius: 999px; background: rgba(20, 22, 34, .86); color: #eef1ff;
  border: 1px solid rgba(255, 255, 255, .18); font-size: 12px; pointer-events: none;
  box-shadow: 0 6px 20px rgba(0,0,0,.3); opacity: 0; transition: opacity .25s ease;
  z-index: 2147483647; max-width: calc(100vw - 32px); text-align: center;
}
.audio-hint.show { opacity: 1; }
.choice-backdrop {
  position: fixed; inset: 0; z-index: 2147483647; display: flex; align-items: center; justify-content: center; padding: 20px; pointer-events: auto;
  background: rgba(6, 7, 12, .72); backdrop-filter: blur(4px); color: #e9ecf5;
  font: 14px/1.6 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif;
}
.choice-modal {
  width: min(460px, 100%); padding: 22px 24px 18px; border-radius: 16px;
  background: linear-gradient(180deg, #23263a, #1a1c2b); border: 1px solid rgba(255,255,255,.12);
  box-shadow: 0 24px 70px rgba(0,0,0,.5);
}
.choice-modal h3 { margin: 0 0 10px; font-size: 17px; font-weight: 700; color: #fff; }
.choice-modal p { margin: 0 0 12px; color: #c3c8dc; white-space: pre-wrap; word-break: break-word; font: 12px/1.6 ui-monospace, Consolas, monospace; max-height: 240px; overflow: auto; }
.choice-actions { display: flex; justify-content: flex-end; gap: 9px; margin-top: 14px; }
.rmo-fs-btn {
  position: fixed; right: calc(14px + env(safe-area-inset-right)); bottom: calc(100px + env(safe-area-inset-bottom));
  z-index: 2147483647; width: 38px; height: 38px; border-radius: 50%; pointer-events: auto; cursor: pointer;
  border: 1px solid rgba(255,255,255,.16); background: rgba(20, 22, 34, .72); color: #eef1ff;
  display: grid; place-items: center; box-shadow: 0 4px 16px rgba(0,0,0,.26);
  backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px); opacity: .55;
  transition: opacity .2s ease, background .2s ease; padding: 0;
}
.rmo-fs-btn:hover { opacity: 1; background: rgba(40, 44, 68, .9); }
.rmo-fs-btn.hidden { display: none; }
.rmo-fs-btn svg { width: 18px; height: 18px; display: block; }
.rmo-fs-btn:focus-visible { outline: 2px solid #aab4ff; outline-offset: 2px; }
:host([data-touch="1"]) .rmo-fs-btn {
  top: calc(100px + env(safe-area-inset-top)); bottom: auto; right: calc(12px + env(safe-area-inset-right));
}
@media (pointer: coarse) {
  .rmo-fs-btn { width: 44px; height: 44px; }
  .rmo-fs-btn svg { width: 20px; height: 20px; }
}
.game-closed {
  position: fixed; inset: 0; z-index: 2147483647; display: flex; align-items: center; justify-content: center; padding: 32px;
  background: radial-gradient(700px 360px at 50% 0%, rgba(104, 120, 255, .18), transparent 65%), #15161c;
  color: #e8e8ef; text-align: center; pointer-events: auto;
  font: 14px/1.65 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif;
}
.game-closed-box { max-width: 460px; display: flex; flex-direction: column; align-items: center; gap: 12px; }
.game-closed h2 { margin: 0; font-size: 20px; font-weight: 700; color: #fff; }
.game-closed p { margin: 0; color: #c3c8dc; word-break: break-word; }
.game-closed a {
  display: inline-flex; align-items: center; padding: 10px 18px; border-radius: 9px;
  background: #aab4ff; color: #0e1020; font-weight: 700; text-decoration: none;
  transition: filter .15s ease;
}
.game-closed a:hover { filter: brightness(1.08); }
.game-closed a:focus-visible { outline: 2px solid #fff; outline-offset: 2px; }
.modal button:focus-visible, .choice-actions button:focus-visible { outline: 2px solid #aab4ff; outline-offset: 2px; }
@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after {
    animation-duration: .01ms !important;
    animation-iteration-count: 1 !important;
    transition-duration: .01ms !important;
  }
}
`;

const FULLSCREEN_ENTER_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9V4h5M20 9V4h-5M20 15v5h-5M4 15v5h5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
const FULLSCREEN_EXIT_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 4v5H4M15 4v5h5M15 20v-5h5M9 20v-5H4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`;

function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

export class RuntimeUI {
  readonly host: HTMLElement;
  readonly root: ShadowRoot;
  private pill: HTMLElement;
  private dot: HTMLElement;
  private label: HTMLElement;
  private backdrop: HTMLElement;
  private modalBody: HTMLElement;
  private notice: HTMLElement;
  private noticeTimer: number | null = null;
  private audioHint: HTMLElement;
  private fullscreenBtn: HTMLButtonElement;
  private syncer: Syncer;
  private managerUrl: string;
  private lastConflictKey = "";
  private choiceStack: Array<{ wrap: HTMLElement; cancel: () => void }> = [];
  private live: HTMLElement;
  private isOnline = typeof navigator === "undefined" || navigator.onLine !== false;
  private observedBody: HTMLElement | null = null;
  private domObserver: MutationObserver | null = null;
  readonly touch: TouchControls;
  onFullscreenToggle?: () => void;

  constructor(syncer: Syncer, managerUrl: string) {
    this.syncer = syncer;
    this.managerUrl = managerUrl;
    this.host = document.createElement("div");
    this.host.id = "rmo-sync-host";
    this.host.setAttribute("style", "position:fixed;inset:0;width:0;height:0;z-index:2147483647;pointer-events:none;");
    this.root = this.host.attachShadow({ mode: "open" });
    const style = document.createElement("style");
    style.textContent = CSS;
    this.root.appendChild(style);

    this.pill = document.createElement("div");
    this.pill.className = "pill";
    this.pill.setAttribute("role", "button");
    this.pill.setAttribute("tabindex", "0");
    this.pill.title = t("Cloud save status");
    this.dot = document.createElement("span");
    this.dot.className = "dot";
    this.label = document.createElement("span");
    this.label.className = "label";
    this.pill.append(this.dot, this.label);
    this.pill.style.pointerEvents = "auto";
    this.root.appendChild(this.pill);

    this.fullscreenBtn = document.createElement("button");
    this.fullscreenBtn.type = "button";
    this.fullscreenBtn.className = "rmo-fs-btn hidden";
    this.fullscreenBtn.innerHTML = FULLSCREEN_ENTER_SVG;
    this.fullscreenBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      this.onFullscreenToggle?.();
    });
    this.fullscreenBtn.addEventListener("contextmenu", (e) => e.preventDefault());
    this.root.appendChild(this.fullscreenBtn);
    this.setFullscreenState(false, false);

    this.backdrop = document.createElement("div");
    this.backdrop.className = "backdrop";
    this.backdrop.setAttribute("role", "dialog");
    this.backdrop.setAttribute("aria-modal", "true");
    this.backdrop.setAttribute("aria-labelledby", "rmo-conflict-title");
    this.modalBody = document.createElement("div");
    this.modalBody.className = "modal";
    this.backdrop.appendChild(this.modalBody);
    this.root.appendChild(this.backdrop);

    this.notice = document.createElement("div");
    this.notice.className = "notice";
    this.notice.setAttribute("role", "alert");
    this.root.appendChild(this.notice);

    this.audioHint = document.createElement("div");
    this.audioHint.className = "audio-hint";
    this.audioHint.setAttribute("role", "status");
    this.audioHint.setAttribute("aria-live", "polite");
    this.audioHint.textContent = t("Click anywhere to enable sound");
    this.root.appendChild(this.audioHint);

    this.touch = new TouchControls(this.root, (visible) => {
      this.host.dataset.touch = visible ? "1" : "0";
    });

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
    this.pill.addEventListener("click", () => this.onPillClick());
    this.pill.addEventListener("keydown", (e) => {
      if (e.key !== "Enter" && e.key !== " ") return;
      e.preventDefault();
      e.stopPropagation();
      this.onPillClick();
    });
    this.live = document.createElement("div");
    this.live.className = "live";
    this.live.setAttribute("role", "status");
    this.live.setAttribute("aria-live", "polite");
    this.live.setAttribute("aria-atomic", "true");
    this.root.appendChild(this.live);
    const onConnectivityChange = () => {
      this.isOnline = typeof navigator === "undefined" || navigator.onLine !== false;
      this.update(this.syncer.snapshot());
    };
    window.addEventListener("online", onConnectivityChange);
    window.addEventListener("offline", onConnectivityChange);
    document.addEventListener("fullscreenchange", () => this.reattach());
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState !== "hidden") this.reattach();
    });
    // Watch direct document/body child changes (game DOM wipes and body
    // replacement) instead of polling tightly; the slow interval is only a
    // fallback for exotic hosts.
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
    if (target && this.host.parentElement !== target) {
      target.appendChild(this.host);
    }
    this.watchBody();
  }

  setStatusVisible(visible: boolean) {
    this.pill.style.display = visible ? "" : "none";
  }

  isFullscreenControlEvent(ev: any): boolean {
    try {
      const path = typeof ev?.composedPath === "function" ? ev.composedPath() : null;
      if (!Array.isArray(path)) return false;
      return path.some((el: any) => el === this.fullscreenBtn || el?.dataset?.action === "fullscreen");
    } catch {
      return false;
    }
  }

  setFullscreenState(full: boolean, available = true) {
    if (!this.fullscreenBtn) return;
    this.fullscreenBtn.classList.toggle("hidden", !available);
    const state = full ? "exit" : "enter";
    if (this.fullscreenBtn.dataset.state !== state) {
      this.fullscreenBtn.dataset.state = state;
      this.fullscreenBtn.innerHTML = full ? FULLSCREEN_EXIT_SVG : FULLSCREEN_ENTER_SVG;
    }
    const label = full ? t("Exit fullscreen") : t("Enter fullscreen");
    this.fullscreenBtn.title = label;
    this.fullscreenBtn.setAttribute("aria-label", label);
    this.fullscreenBtn.setAttribute("aria-pressed", full ? "true" : "false");
  }

  notify(message: string, durationMs = 5000) {
    try {
      this.notice.textContent = message;
      this.notice.classList.add("show");
      if (this.noticeTimer !== null) clearTimeout(this.noticeTimer);
      this.noticeTimer = window.setTimeout(() => {
        this.noticeTimer = null;
        this.notice.classList.remove("show");
      }, durationMs);
    } catch {
      /* ignore */
    }
  }

  confirmChoice(title: string, message: string, confirmLabel: string, cancelLabel: string, danger = false): Promise<boolean> {
    return new Promise((resolve) => {
      try {
        const wrap = document.createElement("div");
        wrap.className = "choice-backdrop";
        wrap.setAttribute("role", "dialog");
        wrap.setAttribute("aria-modal", "true");
        wrap.setAttribute("aria-label", title);
        const modal = document.createElement("div");
        modal.className = "choice-modal";
        const h = document.createElement("h3");
        h.textContent = title;
        const p = document.createElement("p");
        p.textContent = message;
        const actions = document.createElement("div");
        actions.className = "choice-actions";
        const cancel = document.createElement("button");
        cancel.type = "button";
        cancel.className = "ghost";
        cancel.textContent = cancelLabel;
        const confirm = document.createElement("button");
        confirm.type = "button";
        confirm.textContent = confirmLabel;
        if (danger) confirm.className = "danger";
        actions.append(cancel, confirm);
        modal.append(h, p, actions);
        wrap.appendChild(modal);
        const previousFocus = ((this.root && (this.root as any).activeElement) || document.activeElement) as HTMLElement | null;
        this.root.appendChild(wrap);
        try {
          cancel.focus({ preventScroll: true });
        } catch {
          /* ignore */
        }
        let finished = false;
        const finish = (value: boolean) => {
          if (finished) return;
          finished = true;
          const idx = this.choiceStack.findIndex((entry) => entry.wrap === wrap);
          if (idx >= 0) this.choiceStack.splice(idx, 1);
          try {
            document.removeEventListener("keydown", onKey, true);
          } catch {
            /* ignore */
          }
          try {
            wrap.remove();
          } catch {
            /* ignore */
          }
          try {
            if (previousFocus && previousFocus.isConnected !== false) {
              previousFocus.focus?.({ preventScroll: true });
            }
          } catch {
            /* ignore */
          }
          resolve(value);
        };
        const entry = { wrap, cancel: () => finish(false) };
        this.choiceStack.push(entry);
        const onKey = (e: KeyboardEvent) => {
          if (e.key !== "Escape") return;
          if (this.choiceStack[this.choiceStack.length - 1]?.wrap !== wrap) return;
          e.preventDefault();
          e.stopPropagation();
          finish(false);
        };
        cancel.addEventListener("click", () => finish(false));
        confirm.addEventListener("click", () => finish(true));
        wrap.addEventListener("keydown", (e) => {
          e.stopPropagation();
          if (e.key === "Tab") {
            const active = ((this.root && (this.root as any).activeElement) || document.activeElement) as HTMLElement | null;
            const next = e.shiftKey ? cancel : confirm;
            if (active !== next) {
              e.preventDefault();
              next.focus();
            }
          }
        });
        try {
          document.addEventListener("keydown", onKey, true);
        } catch {
          /* ignore */
        }
      } catch {
        resolve(false);
      }
    });
  }

  showGameClosed(detail: string, managerUrl: string) {
    try {
      if (this.root.querySelector(".game-closed")) return;
      const overlay = document.createElement("div");
      overlay.className = "game-closed";
      overlay.setAttribute("role", "alertdialog");
      overlay.setAttribute("aria-modal", "true");
      overlay.setAttribute("aria-label", t("This game is outside its availability window"));
      const box = document.createElement("div");
      box.className = "game-closed-box";
      const title = document.createElement("h2");
      title.textContent = t("This game is outside its availability window");
      const message = document.createElement("p");
      message.textContent = detail;
      const link = document.createElement("a");
      link.href = managerUrl || "/";
      link.textContent = t("Back to manager");
      box.append(title, message, link);
      overlay.appendChild(box);
      this.root.appendChild(overlay);
    } catch {
      /* ignore */
    }
  }

  showAudioHint() {
    try {
      this.audioHint.classList.add("show");
    } catch {
      /* ignore */
    }
  }

  hideAudioHint() {
    try {
      this.audioHint.classList.remove("show");
    } catch {
      /* ignore */
    }
  }

  update(snap: SyncSnapshot) {
    const showOffline = !this.isOnline && snap.state !== "auth" && snap.state !== "conflict" && snap.state !== "paused";
    const visualState = showOffline ? "offline" : snap.state;
    if (this.pill.dataset.state !== visualState) this.pill.dataset.state = visualState;
    let text = t("Cloud synced");
    if (showOffline) text = t("Offline · changes will sync when reconnected");
    if (snap.state === "syncing")
      text =
        snap.pending > 0
          ? t("Syncing saves") +
            ` (${snap.pending}${snap.pendingBytes > 0 ? " · " + formatBytes(snap.pendingBytes) : ""}${
              snap.progress && snap.progress.total > 0
                ? ` · ${snap.progress.name} ${Math.min(100, Math.round((snap.progress.sent / snap.progress.total) * 100))}%`
                : ""
            })`
          : t("Syncing saves…");
    else if (snap.state === "error") text = t("Sync failed · Click to retry");
    else if (snap.state === "conflict")
      text =
        snap.conflictCount > 1
          ? t("Save conflict") + ` (${snap.conflictCount}) · ` + t("Click to resolve")
          : t("Save conflict · Click to resolve");
    else if (snap.state === "auth") text = t("Session expired · Return to manager");
    else if (snap.state === "paused") text = t("Sync paused · Click to resume");
    if (this.label.textContent !== text) {
      this.label.textContent = text;
      this.live.textContent = text;
      this.pill.setAttribute("aria-label", text);
    }
    let title = showOffline ? t("Offline · changes will sync when reconnected") : snap.message || t("Cloud save status");
    if (snap.state === "syncing" && snap.pendingNames.length > 0) {
      const shown = snap.pendingNames.slice(0, 8).join(", ");
      const more = snap.pendingNames.length > 8 ? ` … (+${snap.pendingNames.length - 8})` : "";
      title += `\n${t("Pending")}: ${shown}${more}`;
    }
    if (snap.state === "synced" && snap.lastSyncedAt > 0) {
      try {
        title += ` · ${t("Last synced")}: ${new Date(snap.lastSyncedAt).toLocaleTimeString()}`;
      } catch {
        /* ignore locale issues */
      }
    }
    if (this.pill.title !== title) this.pill.title = title;

    if (snap.state === "conflict" && snap.conflict) {
      const key = `${snap.conflict.name}:${snap.conflict.serverVersion}:${snap.conflict.local?.length ?? -1}`;
      if (key !== this.lastConflictKey) {
        this.lastConflictKey = key;
        this.showConflict(snap);
      }
      if (!this.backdrop.classList.contains("show")) this.backdrop.classList.add("show");
    } else {
      if (this.backdrop.classList.contains("show")) this.backdrop.classList.remove("show");
      if (this.lastConflictKey !== "") this.lastConflictKey = "";
      if (this.modalBody.firstChild) this.modalBody.innerHTML = "";
    }
  }

  private onPillClick() {
    const snap = this.syncer.snapshot();
    if (snap.state === "error") {
      this.syncer.retryNow();
    } else if (snap.state === "auth") {
      window.location.href = this.managerUrl;
    } else if (snap.state === "conflict") {
      this.backdrop.classList.add("show");
    } else if (snap.state === "paused") {
      this.syncer.setPaused(false);
    }
  }

  private showConflict(snap: SyncSnapshot) {
    const c = snap.conflict!;
    const body = this.modalBody;
    body.innerHTML = "";
    const h = document.createElement("h3");
    h.id = "rmo-conflict-title";
    h.textContent = t("Save sync conflict") + (snap.conflictCount > 1 ? ` (${snap.conflictCount})` : "");
    const p1 = document.createElement("p");
    p1.textContent = t(
      "This save file was changed on another page, device or in the manager. Cloud sync is paused to avoid overwriting newer progress:"
    );
    const code = document.createElement("code");
    code.textContent = c.name;
    const p2 = document.createElement("p");
    p2.textContent = c.serverDeleted
      ? t("This save has been deleted in the cloud. You can recreate it with the local version, or discard local changes and reload.")
      : t("Cloud currently has v") +
        c.serverVersion +
        t(
          ". You can overwrite the cloud with this page's local version (older revisions stay in history), or download the cloud version/local copy before reloading."
        );
    const actions = document.createElement("div");
    actions.className = "actions";
    const dangerActions = document.createElement("div");
    dangerActions.className = "actions actions-danger";

    const btnOverwrite = document.createElement("button");
    btnOverwrite.className = "danger";
    btnOverwrite.textContent = t("Overwrite cloud with local version");
    btnOverwrite.addEventListener("click", async () => {
      const ok = await this.confirmChoice(
        t("Overwrite cloud with local version"),
        t("Overwrite the cloud save with the local version from this page?"),
        t("Confirm"),
        t("Cancel"),
        true
      );
      if (!ok) return;
      this.backdrop.classList.remove("show");
      this.syncer.resolveOverwrite();
    });

    const downloadBytes = (bytes: Uint8Array, suffix: string) => {
      const blob = new Blob([bytes as unknown as BlobPart], { type: "application/octet-stream" });
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = c.name + suffix;
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
    };

    const btnDownload = document.createElement("button");
    btnDownload.className = "ghost";
    btnDownload.textContent = t("Download local copy");
    btnDownload.disabled = !c.local;
    btnDownload.addEventListener("click", () => {
      if (!c.local) return;
      downloadBytes(c.local, ".local");
    });

    const decodeText = (bytes: Uint8Array): string | null => {
      let bad = 0;
      const sample = Math.min(bytes.length, 4096);
      for (let i = 0; i < sample; i++) {
        const b = bytes[i];
        if (b < 9 || (b > 13 && b < 32)) bad++;
      }
      if (sample > 0 && bad > sample * 0.05) return null;
      try {
        return utf8Decode(bytes);
      } catch {
        return null;
      }
    };
    const renderDiff = (container: HTMLElement, local: Uint8Array, server: Uint8Array) => {
      container.innerHTML = "";
      const lText = decodeText(local);
      const sText = decodeText(server);
      if (lText === null || sText === null) {
        const pushLine = (text: string, cls: string) => {
          if (container.childElementCount >= 60) return;
          const line = document.createElement("div");
          line.className = cls;
          line.textContent = text;
          container.appendChild(line);
        };
        const minLen = Math.min(local.length, server.length);
        let firstDiff = -1;
        for (let i = 0; i < minLen; i++) {
          if (local[i] !== server[i]) {
            firstDiff = i;
            break;
          }
        }
        if (firstDiff < 0 && local.length !== server.length) firstDiff = minLen;
        pushLine(t("Local ") + local.length + t(" bytes / cloud ") + server.length + t(" bytes (binary content)"), "ctx");
        if (firstDiff >= 0) {
          pushLine(
            t("First differing byte offset: ") +
              firstDiff +
              (firstDiff < minLen
                ? ` (local 0x${local[firstDiff].toString(16).padStart(2, "0")}, cloud 0x${server[firstDiff].toString(16).padStart(2, "0")})`
                : ""),
            "ctx"
          );
          const hexLine = (bytes: Uint8Array, prefix: string, cls: string) => {
            const start = Math.max(0, firstDiff - 16);
            const end = Math.min(bytes.length, firstDiff + 32);
            let hex = "";
            for (let i = start; i < end; i++) {
              hex += bytes[i].toString(16).padStart(2, "0") + (i === firstDiff ? "│" : " ");
            }
            pushLine(`${prefix} @${start}: ${hex}`, cls);
          };
          hexLine(local, t("Local"), "del");
          hexLine(server, t("Cloud"), "add");
        }
        return;
      }
      const a = lText.split(/\r?\n/);
      const b = sText.split(/\r?\n/);
      let prefix = 0;
      while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) prefix++;
      let suffix = 0;
      while (suffix < a.length - prefix && suffix < b.length - prefix && a[a.length - 1 - suffix] === b[b.length - 1 - suffix]) {
        suffix++;
      }
      const removed = a.slice(prefix, a.length - suffix);
      const added = b.slice(prefix, b.length - suffix);
      if (removed.length === 0 && added.length === 0) {
        container.textContent = t("Text content is identical (byte/encoding differs)");
        return;
      }
      const pushLine = (text: string, cls: string) => {
        if (container.childElementCount >= 120) return;
        const line = document.createElement("div");
        line.className = cls;
        line.textContent = text;
        container.appendChild(line);
      };
      for (let i = Math.max(0, prefix - 2); i < prefix; i++) pushLine("  " + a[i], "ctx");
      for (const line of removed.slice(0, 60)) pushLine("- " + line, "del");
      if (removed.length > 60) pushLine(`- … (+${removed.length - 60})`, "del");
      for (const line of added.slice(0, 60)) pushLine("+ " + line, "add");
      if (added.length > 60) pushLine(`+ … (+${added.length - 60})`, "add");
      for (let i = a.length - suffix; i < Math.min(a.length, a.length - suffix + 2); i++) pushLine("  " + a[i], "ctx");
    };

    const btnMerge = document.createElement("button");
    btnMerge.className = "ghost";
    btnMerge.textContent = t("Try three-way merge");
    btnMerge.disabled = !c.local || !!c.serverDeleted || !(c.base && c.base.length);
    const mergeStatus = document.createElement("p");
    mergeStatus.setAttribute("role", "status");
    btnMerge.addEventListener("click", async () => {
      if (btnMerge.disabled) return;
      btnMerge.disabled = true;
      btnMerge.textContent = t("Merging…");
      const ok = await this.syncer.resolveMergedConflict();
      if (ok) {
        mergeStatus.textContent = t("Merged changes uploaded");
        this.backdrop.classList.remove("show");
        return;
      }
      mergeStatus.textContent = t("Three-way merge failed (overlapping changes or binary save)");
      btnMerge.textContent = t("Try three-way merge");
      btnMerge.disabled = false;
    });

    const btnDiff = document.createElement("button");
    btnDiff.className = "ghost";
    btnDiff.textContent = t("Compare");
    btnDiff.disabled = !c.local || c.serverDeleted;
    btnDiff.addEventListener("click", async () => {
      if (btnDiff.disabled || !c.local) return;
      btnDiff.disabled = true;
      btnDiff.textContent = t("Comparing…");
      try {
        const data = await this.syncer.fetchServerCopy(c.name);
        if (!data) {
          btnDiff.textContent = t("Cloud version not found");
          return;
        }
        const diffEl = document.createElement("div");
        diffEl.className = "diff";
        renderDiff(diffEl, c.local, data);
        const old = body.querySelector(".diff");
        if (old) old.remove();
        body.insertBefore(diffEl, actions);
        btnDiff.textContent = t("Compare");
        btnDiff.disabled = false;
      } catch {
        btnDiff.textContent = t("Compare failed, click to retry");
        btnDiff.disabled = false;
      }
    });

    const btnServer = document.createElement("button");
    btnServer.className = "ghost";
    btnServer.textContent = t("Download cloud version");
    btnServer.disabled = c.serverDeleted;
    btnServer.addEventListener("click", async () => {
      if (btnServer.disabled) return;
      btnServer.disabled = true;
      btnServer.textContent = t("Fetching cloud version…");
      try {
        const data = await this.syncer.fetchServerCopy(c.name);
        if (!data) {
          btnServer.textContent = t("Cloud version not found");
          return;
        }
        downloadBytes(data, ".server");
        btnServer.textContent = t("Download cloud version");
        btnServer.disabled = false;
      } catch {
        btnServer.textContent = t("Fetch failed, click to retry");
        btnServer.disabled = false;
      }
    });

    const btnDiscard = document.createElement("button");
    btnDiscard.className = "ghost";
    btnDiscard.textContent = t("Discard local changes and reload");
    btnDiscard.addEventListener("click", async () => {
      const ok = await this.confirmChoice(
        t("Discard local changes and reload"),
        t("Discard unsynced changes from this page and reload?"),
        t("Confirm"),
        t("Cancel"),
        true
      );
      if (!ok) return;
      btnDiscard.disabled = true;
      (window as any).__rmoDiscarding = true;
      try {
        await this.syncer.discardPending();
      } catch {
        /* best-effort; reload still restores the cloud snapshot */
      }
      window.location.reload();
    });

    actions.append(btnMerge, btnDiff, btnServer, btnDownload);
    if (snap.conflictCount > 1) {
      const btnServerAll = document.createElement("button");
      btnServerAll.className = "ghost";
      btnServerAll.textContent = t("Use cloud versions for all ({count})", { count: snap.conflictCount });
      btnServerAll.addEventListener("click", async () => {
        const ok = await this.confirmChoice(
          t("Use cloud versions for all ({count})", { count: snap.conflictCount }),
          t("Use the cloud version for all queued save conflicts? Local changes to these files will be dropped."),
          t("Confirm"),
          t("Cancel"),
          true
        );
        if (!ok) return;
        btnServerAll.disabled = true;
        const done = await this.syncer.resolveUseServerAll();
        if (!done) {
          btnServerAll.disabled = false;
          mergeStatus.textContent = t("Failed to fetch cloud versions; conflicts were kept");
        }
      });
      const btnOverwriteAll = document.createElement("button");
      btnOverwriteAll.className = "danger";
      btnOverwriteAll.textContent = t("Overwrite cloud with all local versions ({count})", { count: snap.conflictCount });
      btnOverwriteAll.addEventListener("click", async () => {
        const ok = await this.confirmChoice(
          t("Overwrite cloud with all local versions ({count})", { count: snap.conflictCount }),
          t("Overwrite the cloud save files with the local versions from this page?"),
          t("Confirm"),
          t("Cancel"),
          true
        );
        if (!ok) return;
        this.backdrop.classList.remove("show");
        this.syncer.resolveOverwriteAll();
      });
      actions.append(btnServerAll);
      dangerActions.append(btnOverwriteAll);
    }
    dangerActions.append(btnDiscard, btnOverwrite);
    const hint = document.createElement("div");
    hint.className = "hint";
    hint.textContent =
      (snap.conflictCount > 1 ? t("{count} more save conflicts will appear after this one. ", { count: snap.conflictCount - 1 }) : "") +
      t(
        "Tip: when multiple tabs play the same game, usually only the last page that saved can sync directly. Download the cloud version before overwriting if you want a backup."
      );
    body.append(h, p1, code, p2, mergeStatus, actions, dangerActions, hint);
    try {
      const focusTarget = [btnMerge, btnServer, btnDiff, btnDownload, btnDiscard, btnOverwrite].find((btn) => !btn.disabled);
      focusTarget?.focus({ preventScroll: true });
    } catch {
      /* ignore */
    }
  }
}
