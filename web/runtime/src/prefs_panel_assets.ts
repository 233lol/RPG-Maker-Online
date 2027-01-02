import type { GamepadAction, TouchButtonId } from "./prefs";
import type { MessageKey } from "./i18n";

// Shadow-DOM styles and button label tables shared by the runtime settings panel.
// Gear rules are also injected alone for the lightweight pre-init launcher.
export const PREFS_GEAR_CSS = `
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
@media (pointer: coarse) {
  .gear { width: 44px; height: 44px; }
  .gear svg { width: 20px; height: 20px; }
}
`;

export const PREFS_PANEL_CSS = `
:host {
  all: initial;
  position: fixed !important; inset: 0 !important; width: 0 !important; height: 0 !important;
  z-index: 2147483647 !important; pointer-events: none !important;
  font: 13px/1.5 "Microsoft YaHei", system-ui, -apple-system, "Segoe UI", sans-serif;
}
${PREFS_GEAR_CSS}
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
  width: min(560px, 100%); max-height: min(86vh, 720px); max-height: min(86dvh, 720px); overflow: auto; padding: 22px 24px 18px; border-radius: 16px;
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
.modal .tab {
  flex: none; padding: 7px 12px; border-radius: 8px; border: 1px solid transparent;
  background: transparent; color: #a9b0c9; font: 600 12.5px/1 "Microsoft YaHei", system-ui, sans-serif;
  cursor: pointer; white-space: nowrap;
}
.modal .tab:hover { color: #fff; background: rgba(255,255,255,.06); }
.modal .tab.active { color: #fff; background: rgba(143,155,255,.18); border-color: rgba(143,155,255,.5); }
.panel[hidden] { display: none; }
.panel > .section-title:first-child { margin-top: 0; padding-top: 0; border-top: 0; }
.modal .modal-close {
  flex: none; width: 30px; height: 30px; padding: 0; border-radius: 8px;
  border: 1px solid rgba(255,255,255,.14); background: rgba(255,255,255,.06);
  color: #dfe3f5; font: 400 20px/1 system-ui, sans-serif; cursor: pointer;
  display: grid; place-items: center;
}
.modal .modal-close:hover { background: rgba(255,255,255,.12); color: #fff; }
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
.status.diagnostics { max-height: 220px; overflow: auto; white-space: pre; font: 11px/1.5 ui-monospace, Consolas, monospace; word-break: normal; }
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
@media (max-width: 480px) {
  .modal { padding: 16px 14px 14px; }
  .keys { grid-template-columns: 1fr; }
  .row { flex-wrap: wrap; }
  select, input[type=text] { max-width: 100%; }
}
@media (pointer: coarse) {
  .cheat-fab { min-height: 44px; padding: 0 14px; }
  .modal .modal-close { width: 44px; height: 44px; }
  .modal .tab { min-height: 44px; padding: 8px 14px; display: inline-flex; align-items: center; }
  .quick button.btn, .preset-actions button.btn, .actions button.btn, .pending button {
    min-height: 44px; padding: 10px 14px; display: inline-flex; align-items: center; justify-content: center;
  }
  select, input[type=text] { min-height: 44px; }
  .row { min-height: 44px; }
  input[type=checkbox] { width: 22px; height: 22px; }
  textarea[data-field=preset] { min-height: 88px; }
}
@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after {
    animation-duration: .01ms !important;
    animation-iteration-count: 1 !important;
    transition-duration: .01ms !important;
  }
}
`;

export const BUTTON_LABELS: { id: TouchButtonId; label: MessageKey }[] = [
  { id: "up", label: "D-pad up" },
  { id: "down", label: "D-pad down" },
  { id: "left", label: "D-pad left" },
  { id: "right", label: "D-pad right" },
  { id: "a", label: "A Confirm" },
  { id: "b", label: "B Cancel" },
  { id: "menu", label: "Menu" },
  { id: "fast", label: "Fast" },
];

export const GAMEPAD_KEY_LABELS: { id: GamepadAction; label: MessageKey }[] = [
  { id: "a", label: "Gamepad A" },
  { id: "b", label: "Gamepad B" },
  { id: "fast", label: "Gamepad X" },
  { id: "menu", label: "Gamepad Start" },
  { id: "up", label: "Gamepad Up" },
  { id: "down", label: "Gamepad Down" },
  { id: "left", label: "Gamepad Left" },
  { id: "right", label: "Gamepad Right" },
  { id: "shoulderL", label: "Left shoulder LB" },
  { id: "shoulderR", label: "Right shoulder RB" },
  { id: "triggerL", label: "Left trigger LT" },
  { id: "triggerR", label: "Right trigger RT" },
  { id: "back", label: "Back/Y button" },
  { id: "stickL", label: "Left stick L3" },
  { id: "stickR", label: "Right stick R3" },
];
