import { ref } from "vue";

export type Locale = "zh" | "en" | "ja" | "zh-TW" | "ko";
export const SUPPORTED_LOCALES: readonly Locale[] = ["zh", "en", "ja", "zh-TW", "ko"];
const LOCALE_KEY = "rmo_locale";

export function isLocale(value: string): value is Locale {
  return (SUPPORTED_LOCALES as readonly string[]).includes(value);
}

export function localeLabel(code: Locale): string {
  if (code === "en") return "English";
  if (code === "ja") return "日本語";
  if (code === "zh-TW") return "繁體中文";
  if (code === "ko") return "한국어";
  return "简体中文";
}

export function localeHtmlLang(code: Locale): string {
  if (code === "en") return "en";
  if (code === "ja") return "ja";
  if (code === "zh-TW") return "zh-TW";
  if (code === "ko") return "ko";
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
    if (low.startsWith("ja")) return "ja";
    if (low.startsWith("ko")) return "ko";
    if (low) return "en";
  } catch {
    /* ignore */
  }
  return "zh";
}

type Dictionary = Record<string, string>;

// Chinese source strings are the keys, so the default locale needs no
// dictionary at all. English, Japanese and Traditional Chinese dictionaries are
// split into async chunks and loaded only when that locale is selected.
const dictionaries: Partial<Record<Exclude<Locale, "zh">, Dictionary>> = {};
const dictionaryLoads: Partial<Record<Exclude<Locale, "zh">, Promise<Dictionary>>> = {};
const localeVersion = ref(0);

async function loadDictionary(code: Exclude<Locale, "zh">): Promise<Dictionary | null> {
  if (dictionaries[code]) return dictionaries[code]!;
  let pending = dictionaryLoads[code];
  if (!pending) {
    pending =
      code === "en"
        ? import("./locales/en.ts").then((m) => m.en)
        : code === "ja"
          ? import("./locales/ja.ts").then((m) => m.ja)
          : code === "ko"
            ? import("./locales/ko.ts").then((m) => m.ko)
            : import("./locales/zh_tw.ts").then((m) => m.zhTW);
    dictionaryLoads[code] = pending;
  }
  try {
    const dict = await pending;
    dictionaries[code] = dict;
    localeVersion.value++;
    return dict;
  } catch {
    delete dictionaryLoads[code];
    return null;
  }
}

export function ensureLocale(code: Locale): Promise<void> {
  if (code === "zh") return Promise.resolve();
  return loadDictionary(code).then(() => undefined);
}

export const locale = ref<Locale>(readLocale());

export function t(zh: string, vars?: Record<string, string | number>): string {
  // Read the version ref so Vue re-renders translated templates once an
  // asynchronously loaded dictionary arrives.
  void localeVersion.value;
  let s = zh;
  if (locale.value === "en") s = dictionaries.en?.[zh] || zh;
  else if (locale.value === "ja") s = dictionaries.ja?.[zh] || zh;
  else if (locale.value === "zh-TW") s = dictionaries["zh-TW"]?.[zh] || zh;
  else if (locale.value === "ko") s = dictionaries.ko?.[zh] || zh;
  if (vars) {
    for (const k of Object.keys(vars)) {
      s = s.split("{" + k + "}").join(String(vars[k]));
    }
  }
  return s;
}

export function setLocale(next: Locale): Promise<void> {
  locale.value = next;
  try {
    localStorage.setItem(LOCALE_KEY, next);
    document.documentElement.lang = localeHtmlLang(next);
  } catch {
    /* ignore */
  }
  return ensureLocale(next);
}

export function toggleLocale(): Promise<void> {
  return setLocale(locale.value === "zh" ? "en" : "zh");
}

export function localeAcceptLanguage(code: Locale): string {
  return localeHtmlLang(code);
}

export function initLocale(): Promise<void> {
  try {
    document.documentElement.lang = localeHtmlLang(locale.value);
  } catch {
    /* ignore */
  }
  return ensureLocale(locale.value);
}

declare module "vue" {
  interface ComponentCustomProperties {
    $t: typeof t;
  }
}
