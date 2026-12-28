// Shared synthetic keyboard event helpers so the touch pad and native gamepad
// drive the same RPG Maker Input key chain.
export interface KeyInfo {
  key: string;
  code: string;
}

export const KEY_INFO: Record<number, KeyInfo> = {
  8: { key: "Backspace", code: "Backspace" },
  9: { key: "Tab", code: "Tab" },
  13: { key: "Enter", code: "Enter" },
  16: { key: "Shift", code: "ShiftLeft" },
  17: { key: "Control", code: "ControlLeft" },
  27: { key: "Escape", code: "Escape" },
  32: { key: " ", code: "Space" },
  33: { key: "PageUp", code: "PageUp" },
  34: { key: "PageDown", code: "PageDown" },
  35: { key: "End", code: "End" },
  36: { key: "Home", code: "Home" },
  37: { key: "ArrowLeft", code: "ArrowLeft" },
  38: { key: "ArrowUp", code: "ArrowUp" },
  39: { key: "ArrowRight", code: "ArrowRight" },
  40: { key: "ArrowDown", code: "ArrowDown" },
  45: { key: "Insert", code: "Insert" },
  46: { key: "Delete", code: "Delete" },
  65: { key: "a", code: "KeyA" },
  67: { key: "c", code: "KeyC" },
  68: { key: "d", code: "KeyD" },
  69: { key: "e", code: "KeyE" },
  70: { key: "f", code: "KeyF" },
  71: { key: "g", code: "KeyG" },
  72: { key: "h", code: "KeyH" },
  81: { key: "q", code: "KeyQ" },
  83: { key: "s", code: "KeyS" },
  87: { key: "w", code: "KeyW" },
  88: { key: "x", code: "KeyX" },
  90: { key: "z", code: "KeyZ" },
};

// Every code that can appear in defaults or presets must have an option here;
// otherwise the <select> silently shows (and saves) the first option instead.
export const KEY_OPTIONS: { code: number; label: string }[] = [
  { code: 38, label: "↑" },
  { code: 40, label: "↓" },
  { code: 37, label: "←" },
  { code: 39, label: "→" },
  { code: 90, label: "Z" },
  { code: 88, label: "X" },
  { code: 67, label: "C" },
  { code: 65, label: "A" },
  { code: 83, label: "S" },
  { code: 68, label: "D" },
  { code: 81, label: "Q" },
  { code: 87, label: "W" },
  { code: 69, label: "E" },
  { code: 70, label: "F" },
  { code: 71, label: "G" },
  { code: 72, label: "H" },
  { code: 32, label: "Space" },
  { code: 13, label: "Enter" },
  { code: 27, label: "Esc" },
  { code: 16, label: "Shift" },
  { code: 17, label: "Ctrl" },
  { code: 9, label: "Tab" },
  { code: 8, label: "Backspace" },
  { code: 33, label: "PageUp" },
  { code: 34, label: "PageDown" },
  { code: 36, label: "Home" },
  { code: 35, label: "End" },
  { code: 45, label: "Insert" },
  { code: 46, label: "Delete" },
];

export function dispatchKey(type: "keydown" | "keyup", keyCode: number) {
  const info = KEY_INFO[keyCode] || { key: "", code: "" };
  // A plain Event with defined key fields works on Safari/iPadOS where the
  // KeyboardEvent constructor ignores keyCode/which.
  const ev = new Event(type, { bubbles: true, cancelable: true });
  Object.defineProperties(ev, {
    keyCode: { get: () => keyCode },
    which: { get: () => keyCode },
    charCode: { get: () => 0 },
    key: { get: () => info.key },
    code: { get: () => info.code },
    repeat: { get: () => false },
    altKey: { get: () => false },
    ctrlKey: { get: () => false },
    metaKey: { get: () => false },
    shiftKey: { get: () => keyCode === 16 },
  });
  document.dispatchEvent(ev);
}
