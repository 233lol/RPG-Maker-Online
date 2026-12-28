import { ref } from "vue";
// English translations live under ./locales/ so translation data stays separate
// from locale state and lookup logic. Chinese source strings are the keys;
// missing entries fall back to the Chinese source.
import { en } from "./locales/en";
import { zhTW } from "./locales/zh_tw";

export type Locale = "zh" | "en" | "zh-TW";
export const SUPPORTED_LOCALES: readonly Locale[] = ["zh", "en", "zh-TW"];
const LOCALE_KEY = "rmo_locale";

export function isLocale(value: string): value is Locale {
  return value === "zh" || value === "en" || value === "zh-TW";
}

export function localeLabel(code: Locale): string {
  if (code === "en") return "English";
  if (code === "zh-TW") return "繁體中文";
  return "简体中文";
}

export function localeHtmlLang(code: Locale): string {
  if (code === "en") return "en";
  if (code === "zh-TW") return "zh-TW";
  return "zh-CN";
}

function readLocale(): Locale {
  try {
    const saved = localStorage.getItem(LOCALE_KEY);
    if (saved && isLocale(saved)) return saved;
  } catch {
    /* ignore */
  }
  try {
    const preferred = (navigator.languages && navigator.languages[0]) || navigator.language || "";
    const low = preferred.toLowerCase();
    if (low.startsWith("zh")) {
      if (low.includes("hant") || low.startsWith("zh-tw") || low.startsWith("zh-hk") || low.startsWith("zh-mo")) return "zh-TW";
      return "zh";
    }
    if (low) return "en";
  } catch {
    /* ignore */
  }
  return "zh";
}

export const locale = ref<Locale>(readLocale());

export function t(zh: string, vars?: Record<string, string | number>): string {
  let s = zh;
  if (locale.value === "en") s = en[zh] || zh;
  else if (locale.value === "zh-TW") s = zhTW[zh] || zh;
  if (vars) {
    for (const k of Object.keys(vars)) {
      s = s.split("{" + k + "}").join(String(vars[k]));
    }
  }
  return s;
}

export function setLocale(next: Locale) {
  locale.value = next;
  try {
    localStorage.setItem(LOCALE_KEY, next);
    document.documentElement.lang = localeHtmlLang(next);
  } catch {
    /* ignore */
  }
}

export function toggleLocale() {
  setLocale(locale.value === "zh" ? "en" : "zh");
}

export function initLocale() {
  try {
    document.documentElement.lang = localeHtmlLang(locale.value);
  } catch {
    /* ignore */
  }
}

declare module "vue" {
  interface ComponentCustomProperties {
    $t: typeof t;
  }
}
