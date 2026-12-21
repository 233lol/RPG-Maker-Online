// The bundled cheat plugin only listens for its global shortcut; the runtime
// settings panel uses the same Ctrl+C shortcut path so users without a
// physical keyboard (or unaware of the shortcut) can still open it.
export function isCheatMenuAvailable(win: any = typeof window !== "undefined" ? window : null): boolean {
  return !!win && win.__CHEAT_APPLIED__ === true;
}

function makeShortcutEvent(win: any, type: "keydown" | "keyup"): any {
  const Ctor = win.KeyboardEvent || (typeof KeyboardEvent !== "undefined" ? KeyboardEvent : null);
  let ev: any;
  if (Ctor) {
    try {
      ev = new Ctor(type, { key: "c", code: "KeyC", keyCode: 67, which: 67, ctrlKey: true, bubbles: true, cancelable: true });
    } catch {
      ev = new Ctor(type, { key: "c", code: "KeyC", ctrlKey: true, bubbles: true, cancelable: true });
    }
  } else {
    ev = {
      type,
      key: "c",
      code: "KeyC",
      keyCode: 67,
      which: 67,
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
      preventDefault() {},
      stopPropagation() {},
    };
  }
  if (ev.keyCode !== 67) {
    try {
      Object.defineProperty(ev, "keyCode", { value: 67, configurable: true });
    } catch {
      /* ignore */
    }
  }
  if (ev.which !== 67) {
    try {
      Object.defineProperty(ev, "which", { value: 67, configurable: true });
    } catch {
      /* ignore */
    }
  }
  return ev;
}

export function openCheatMenu(win: any = typeof window !== "undefined" ? window : null): boolean {
  if (!isCheatMenuAvailable(win)) return false;
  try {
    const target = win.document && win.document.body ? win.document.body : win;
    target.dispatchEvent(makeShortcutEvent(win, "keydown"));
    target.dispatchEvent(makeShortcutEvent(win, "keyup"));
    return true;
  } catch {
    return false;
  }
}
