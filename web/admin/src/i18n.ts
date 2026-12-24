import { ref } from "vue";
// English translations live under ./locales/ so translation data stays separate
// from locale state and lookup logic. Chinese source strings are the keys;
// missing entries fall back to the Chinese source.
import { en } from "./locales/en";

export type Locale = "zh" | "en";
const LOCALE_KEY = "rmo_locale";

function readLocale(): Locale {
  try {
    const saved = localStorage.getItem(LOCALE_KEY);
    if (saved === "en" || saved === "zh") return saved;
  } catch {
    /* ignore */
  }
  try {
    const preferred = (navigator.languages && navigator.languages[0]) || navigator.language || "";
    if (preferred) return preferred.toLowerCase().startsWith("zh") ? "zh" : "en";
  } catch {
    /* ignore */
  }
  return "zh";
}

export const locale = ref<Locale>(readLocale());

export function t(zh: string, vars?: Record<string, string | number>): string {
  let s = locale.value === "en" ? en[zh] || zh : zh;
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
    document.documentElement.lang = next === "en" ? "en" : "zh-CN";
  } catch {
    /* ignore */
  }
}

export function toggleLocale() {
  setLocale(locale.value === "zh" ? "en" : "zh");
}

export function initLocale() {
  try {
    document.documentElement.lang = locale.value === "en" ? "en" : "zh-CN";
  } catch {
    /* ignore */
  }
}

declare module "vue" {
  interface ComponentCustomProperties {
    $t: typeof t;
  }
}
