// RPG Maker MV chooses the audio extension based on `Utils.isMobileDevice()`:
// desktop gets `.ogg`, mobile (including Android Chrome) gets `.m4a`. PC web
// deployments and encrypted MV games commonly contain only `.ogg`/`.rpgmvo`
// files, so Android Chrome requests missing `.m4a`/`.rpgmvm` files and stays
// silent while desktop browsers play fine. Patch `AudioManager.audioFileExt`
// once the engine scripts have loaded so Android Chrome falls back to `.ogg`.
//
// MZ always uses `.ogg`; plugins that override `audioFileExt` to return
// something else (or already return `.ogg`) are left untouched.

export function installAndroidAudioExtensionFix(win: any, doc: any): void {
  try {
    const ua = String((win.navigator && win.navigator.userAgent) || "");
    if (!/Android/i.test(ua)) return;
  } catch {
    return;
  }

  const patch = (): boolean => {
    const AM = win.AudioManager;
    if (!AM || typeof AM.audioFileExt !== "function") return false;
    if (AM.audioFileExt.__rmoAndroidOgg) return true;
    const orig = AM.audioFileExt;
    const wrapped = function (this: any, ...args: any[]) {
      const ext = orig.apply(this, args);
      if (typeof ext === "string" && /^\.m4a$/i.test(ext)) return ".ogg";
      return ext;
    };
    (wrapped as any).__rmoAndroidOgg = true;
    try {
      AM.audioFileExt = wrapped;
    } catch {
      return false;
    }
    return true;
  };

  if (patch()) return;

  const timers: any[] = [];
  let stopped = false;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    for (const t of timers) {
      try {
        win.clearInterval(t);
      } catch {
        /* ignore */
      }
    }
    timers.length = 0;
  };
  const attempt = () => {
    if (patch()) stop();
  };
  // Game scripts execute after runtime.js, so retry once parsing finishes.
  try {
    if (typeof win.setTimeout === "function") win.setTimeout(attempt, 0);
  } catch {
    /* ignore */
  }
  try {
    if (typeof win.setInterval === "function") timers.push(win.setInterval(attempt, 50));
  } catch {
    /* ignore */
  }
  try {
    if (typeof win.setTimeout === "function") {
      timers.push(
        win.setTimeout(() => {
          attempt();
          stop();
        }, 10000)
      );
    }
  } catch {
    /* ignore */
  }
  try {
    if (doc && typeof doc.addEventListener === "function") doc.addEventListener("DOMContentLoaded", attempt);
  } catch {
    /* ignore */
  }
  try {
    if (typeof win.addEventListener === "function") win.addEventListener("load", attempt);
  } catch {
    /* ignore */
  }
}
