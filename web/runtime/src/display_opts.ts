// Optional display tweaks applied to the game page without touching game files.

export const PIXELATED_STYLE_ID = "rmo-pixelated-style";
export const PIXELATED_CSS = "canvas, img { image-rendering: pixelated !important; }";

export function applyPixelatedRendering(doc: any, enabled: boolean): void {
  if (!doc) return;
  let style: any = null;
  try {
    style = typeof doc.getElementById === "function" ? doc.getElementById(PIXELATED_STYLE_ID) : null;
  } catch {
    style = null;
  }
  if (enabled) {
    if (style) return;
    try {
      const created = doc.createElement("style");
      created.id = PIXELATED_STYLE_ID;
      created.textContent = PIXELATED_CSS;
      const parent = doc.head || doc.documentElement;
      if (parent && typeof parent.appendChild === "function") parent.appendChild(created);
    } catch {
      /* non-browser or restricted document */
    }
  } else if (style) {
    try {
      style.remove();
    } catch {
      /* ignore */
    }
  }
}
