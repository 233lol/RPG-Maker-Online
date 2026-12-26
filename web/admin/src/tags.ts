import type { GamePageLanguage, GameSourcePage, LocalizedTag } from "./types";

const LOCALE_PREFERENCE: Record<string, string[]> = {
  zh: ["zh-CN", "zh", "zh-TW", "ja-JP", "en-US", "ko-KR", "und"],
  en: ["en-US", "en", "ja-JP", "zh-CN", "zh-TW", "ko-KR", "und"],
  ja: ["ja-JP", "ja", "en-US", "zh-CN", "zh-TW", "ko-KR", "und"],
  "zh-TW": ["zh-TW", "zh-Hant", "zh-CN", "ja-JP", "en-US", "ko-KR", "und"],
};

function preferenceFor(locale: string): string[] {
  return LOCALE_PREFERENCE[locale] || ["zh-CN", "zh", "en-US", "ja-JP", "zh-TW", "ko-KR", "und"];
}

export function normalizeTagKey(value: string): string {
  return value.trim().replace(/[，,]/g, "/").replace(/\s+/g, " ").toLowerCase();
}

export function splitLegacyTags(tags: string): string[] {
  return (tags || "")
    .split(/[,，\s]+/)
    .map((tag) => tag.trim())
    .filter(Boolean);
}

export function fallbackLocalizedTags(tags: string): LocalizedTag[] {
  const out: LocalizedTag[] = [];
  const seen = new Set<string>();
  for (const name of splitLegacyTags(tags)) {
    const key = normalizeTagKey(name);
    if (!key || seen.has(key)) continue;
    seen.add(key);
    out.push({ key, names: { und: name } });
  }
  return out;
}

export function gameLocalizedTags(game: { tags?: string; localized_tags?: LocalizedTag[] }): LocalizedTag[] {
  if (game.localized_tags && game.localized_tags.length) return game.localized_tags;
  return fallbackLocalizedTags(game.tags || "");
}

export function localizedTagName(tag: LocalizedTag, locale: string): string {
  const names = tag.names || {};
  for (const lang of preferenceFor(locale)) {
    const value = names[lang];
    if (value && value.trim()) return value;
  }
  for (const value of Object.values(names)) {
    if (value && value.trim()) return value;
  }
  return tag.key;
}

export function mergeLocalizedTags(existing: LocalizedTag[], legacyTags: string): LocalizedTag[] {
  const alias = new Map<string, number>();
  const addAlias = (value: string, index: number) => {
    const key = normalizeTagKey(value);
    if (key && !alias.has(key)) alias.set(key, index);
  };
  existing.forEach((tag, index) => {
    addAlias(tag.key || "", index);
    for (const name of Object.values(tag.names || {})) addAlias(name, index);
  });
  const used = new Set<number>();
  const seen = new Set<string>();
  const out: LocalizedTag[] = [];
  for (const raw of splitLegacyTags(legacyTags)) {
    const key = normalizeTagKey(raw);
    if (!key) continue;
    const idx = alias.get(key);
    if (idx !== undefined && !used.has(idx)) {
      used.add(idx);
      out.push(existing[idx]);
      continue;
    }
    if (seen.has(key)) continue;
    seen.add(key);
    out.push({ key, names: { und: raw } });
  }
  return out;
}

export function tagDisplayKey(tag: LocalizedTag): string {
  return normalizeTagKey(tag.key || Object.values(tag.names || {})[0] || "");
}

export function tagAliases(tag: LocalizedTag): Set<string> {
  const out = new Set<string>();
  const add = (value: string) => {
    const key = normalizeTagKey(value);
    if (key) out.add(key);
  };
  add(tag.key || "");
  for (const value of Object.values(tag.names || {})) add(value);
  return out;
}

export function parseTagFilterValue(value: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of (value || "").split(",")) {
    const key = normalizeTagKey(part);
    if (!key || seen.has(key)) continue;
    seen.add(key);
    out.push(key);
  }
  return out;
}

export function localizedTagSearchText(tags: LocalizedTag[]): string {
  const parts: string[] = [];
  for (const tag of tags) {
    parts.push(tag.key);
    for (const value of Object.values(tag.names || {})) parts.push(value);
  }
  return parts.join(" ");
}

export interface ResolvedPageLanguage {
  lang: string;
  content: GamePageLanguage;
}

export function resolvePageLanguage(page: GameSourcePage | null | undefined, locale: string): ResolvedPageLanguage | null {
  if (!page || !page.languages) return null;
  const entries = Object.entries(page.languages).filter(([, content]) => content && typeof content === "object");
  if (!entries.length) return null;
  const prefs = preferenceFor(locale);
  for (const pref of prefs) {
    const exact = entries.find(([lang]) => lang.toLowerCase() === pref.toLowerCase());
    if (exact) return { lang: exact[0], content: exact[1] };
  }
  for (const pref of prefs) {
    const base = pref.split("-")[0].toLowerCase();
    if (!base || base === "und") continue;
    const partial = entries.find(([lang]) => lang.toLowerCase().split("-")[0] === base);
    if (partial) return { lang: partial[0], content: partial[1] };
  }
  const sorted = [...entries].sort(([a], [b]) => a.localeCompare(b));
  return { lang: sorted[0][0], content: sorted[0][1] };
}
