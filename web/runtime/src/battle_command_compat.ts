// SoR_BattleRingCommand_MZ_Alpha builds battle-command image names from the
// *displayed* command text: "Com_" + Window_ActorCommand command name. Games
// using JtJsonTranslationManager translate those command names (for example
// 攻撃 -> 攻击), so the plugin then requests img/SoRBatCom/Com_攻击.png_ even
// though the pack only contains the original Com_kougeki.png_ asset. Map the
// translated command labels back to the canonical asset slugs.

const SOR_COMMAND_IMAGES: Array<[string, string]> = [
  ["攻撃", "kougeki"],
  ["防御", "bougyo"],
  ["アイテム", "item"],
  ["逃げる", "nigeru"],
  ["魔法", "mahou"],
  ["必殺技", "hissatsuwaza"],
];

const SOR_COMMAND_IMAGE_FALLBACKS: Record<string, string> = {
  攻击: "kougeki",
  攻擊: "kougeki",
  道具: "item",
  物品: "item",
  逃跑: "nigeru",
  逃走: "nigeru",
  逃離: "nigeru",
  必杀技: "hissatsuwaza",
  必殺技: "hissatsuwaza",
};

export function resolveBattleCommandImageName(filename: any, dict?: any): any {
  if (typeof filename !== "string" || !filename.startsWith("Com_")) return filename;
  let label = filename.slice(4);
  let suffix = "";
  if (label.endsWith("_disabled")) {
    suffix = "_disabled";
    label = label.slice(0, -suffix.length);
  }
  let slug = "";
  for (const [original, candidate] of SOR_COMMAND_IMAGES) {
    if (label === original) {
      slug = candidate;
      break;
    }
    if (dict && typeof dict === "object") {
      const translated = dict[original];
      if (typeof translated === "string" && translated && translated === label) {
        slug = candidate;
        break;
      }
    }
  }
  if (!slug) slug = SOR_COMMAND_IMAGE_FALLBACKS[label] || "";
  return slug ? `Com_${slug}${suffix}` : filename;
}

export function installBattleCommandImageCompat(win: any, doc: any): void {
  const patch = (): boolean => {
    const IM = win && win.ImageManager;
    if (!IM || typeof IM.loadBattleCommandSprite !== "function") return false;
    const orig = IM.loadBattleCommandSprite;
    if (orig.__rmoBattleCommandAliases) return true;
    const wrapped = function (this: any, filename: any) {
      const tm = win.TranslationManager;
      const dict = tm && tm._dict;
      return orig.call(this, resolveBattleCommandImageName(filename, dict));
    };
    (wrapped as any).__rmoBattleCommandAliases = true;
    try {
      IM.loadBattleCommandSprite = wrapped;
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
    for (const timer of timers) {
      try {
        win.clearInterval(timer);
      } catch {
        /* ignore */
      }
      try {
        win.clearTimeout(timer);
      } catch {
        /* ignore */
      }
    }
    timers.length = 0;
  };
  const attempt = () => {
    if (patch()) stop();
  };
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
        }, 30000)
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
