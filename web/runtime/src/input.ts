// Shared synthetic keyboard event helpers so the touch pad and native gamepad
// drive the same RPG Maker Input key chain.
export interface KeyInfo {
  key: string;
  code: string;
}

export const KEY_INFO: Record<number, KeyInfo> = {
  37: { key: "ArrowLeft", code: "ArrowLeft" },
  38: { key: "ArrowUp", code: "ArrowUp" },
  39: { key: "ArrowRight", code: "ArrowRight" },
  40: { key: "ArrowDown", code: "ArrowDown" },
  90: { key: "z", code: "KeyZ" },
  88: { key: "x", code: "KeyX" },
  67: { key: "c", code: "KeyC" },
  65: { key: "a", code: "KeyA" },
  83: { key: "s", code: "KeyS" },
  68: { key: "d", code: "KeyD" },
  81: { key: "q", code: "KeyQ" },
  87: { key: "w", code: "KeyW" },
  69: { key: "e", code: "KeyE" },
  70: { key: "f", code: "KeyF" },
  71: { key: "g", code: "KeyG" },
  72: { key: "h", code: "KeyH" },
  32: { key: " ", code: "Space" },
  13: { key: "Enter", code: "Enter" },
  27: { key: "Escape", code: "Escape" },
  16: { key: "Shift", code: "ShiftLeft" },
  17: { key: "Control", code: "ControlLeft" },
};

export const KEY_OPTIONS: { code: number; label: string }[] = [
  { code: 90, label: "Z" },
  { code: 88, label: "X" },
  { code: 67, label: "C" },
  { code: 65, label: "A" },
  { code: 83, label: "S" },
  { code: 68, label: "D" },
  { code: 81, label: "Q" },
  { code: 87, label: "W" },
  { code: 69, label: "E" },
  { code: 32, label: "Space" },
  { code: 13, label: "Enter" },
  { code: 27, label: "Esc" },
  { code: 16, label: "Shift" },
  { code: 17, label: "Ctrl" },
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
