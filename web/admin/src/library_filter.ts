import type { GameSummary, LocalizedTag } from "./types.ts";
import type { LibraryFilter, LibrarySort } from "./library_query.ts";
import { gameLocalizedTags, localizedTagName, localizedTagSearchText, normalizeTagKey, tagAliases } from "./tags.ts";

export interface LibraryTagOption {
  key: string;
  names: Record<string, string>;
  label: string;
  count: number;
}

export const LIBRARY_TAG_COLLAPSED_LIMIT = 12;

const nameCollator = new Intl.Collator("zh-Hans-CN");

export interface LibraryFilterState {
  search: string;
  filter: LibraryFilter;
  status?: string;
  sort: LibrarySort;
  selectedTags: string[];
}

interface LibraryGameIndex {
  search: string;
  aliases: Set<string>;
}

const gameIndexCache = new WeakMap<GameSummary, LibraryGameIndex>();

function gameIndex(game: GameSummary): LibraryGameIndex {
  let cached = gameIndexCache.get(game);
  if (cached) return cached;
  const tags = gameLocalizedTags(game);
  const aliases = new Set<string>();
  for (const tag of tags) {
    for (const alias of tagAliases(tag)) aliases.add(alias);
  }
  const search = [
    game.name,
    game.title,
    game.description,
    game.tags,
    localizedTagSearchText(tags),
    game.developer,
    game.publisher,
    game.engine,
    game.version,
  ]
    .join(" ")
    .toLowerCase();
  cached = { search, aliases };
  gameIndexCache.set(game, cached);
  return cached;
}

/** Applies the library search box, filter tabs, tag chips and sort order. */
export function filterAndSortGames(games: GameSummary[], state: LibraryFilterState): GameSummary[] {
  const q = state.search.trim().toLowerCase();
  const selected = state.selectedTags;
  const list = games.filter((g) => {
    if (state.filter === "favorite" && !g.favorite) return false;
    if (state.filter === "played" && !g.last_played_at) return false;
    if (state.status === "none" && g.status) return false;
    if (state.status && state.status !== "none" && g.status !== state.status) return false;
    if (selected.length) {
      const idx = gameIndex(g);
      if (!selected.every((tag) => idx.aliases.has(tag))) return false;
    }
    if (!q) return true;
    return gameIndex(g).search.includes(q);
  });
  const byName = (a: GameSummary, b: GameSummary) => nameCollator.compare(a.name, b.name);
  const byRecent = (a: GameSummary, b: GameSummary) => (b.last_played_at || 0) - (a.last_played_at || 0);
  switch (state.sort) {
    case "name":
      list.sort(byName);
      break;
    case "favorite":
      list.sort((a, b) => Number(b.favorite) - Number(a.favorite) || byRecent(a, b) || byName(a, b));
      break;
    case "saves":
      list.sort((a, b) => b.save_count - a.save_count || byName(a, b));
      break;
    case "rating":
      list.sort(
        (a, b) =>
          (b.rating_avg || 0) - (a.rating_avg || 0) || (b.rating_count || 0) - (a.rating_count || 0) || byRecent(a, b) || byName(a, b)
      );
      break;
    case "playtime":
      list.sort((a, b) => (b.playtime_seconds || 0) - (a.playtime_seconds || 0) || byRecent(a, b) || byName(a, b));
      break;
    default:
      list.sort((a, b) => byRecent(a, b) || Number(b.favorite) - Number(a.favorite) || byName(a, b));
  }
  return list;
}

/** Groups the localized tags of all games into filter chip options. */
export function buildLibraryTagOptions(games: GameSummary[], locale: string): LibraryTagOption[] {
  const groups = new Map<string, { names: Record<string, string>; games: Set<number> }>();
  for (const g of games) {
    for (const tag of gameLocalizedTags(g)) {
      const key = normalizeTagKey(tag.key) || normalizeTagKey(localizedTagName(tag, "zh"));
      if (!key) continue;
      let group = groups.get(key);
      if (!group) {
        group = { names: {}, games: new Set<number>() };
        groups.set(key, group);
      }
      group.games.add(g.id);
      for (const [lang, name] of Object.entries(tag.names || {})) {
        if (name && !group.names[lang]) group.names[lang] = name;
      }
    }
  }
  return [...groups.entries()]
    .map(([key, group]) => {
      const tag: LocalizedTag = { key, names: group.names };
      return { key, names: group.names, label: localizedTagName(tag, locale), count: group.games.size };
    })
    .sort((a, b) => b.count - a.count || nameCollator.compare(a.label, b.label));
}

/** Limits collapsed tag chips while keeping selected tags visible. */
export function visibleLibraryTagOptions(
  options: LibraryTagOption[],
  selectedTags: string[],
  expanded: boolean,
  limit = LIBRARY_TAG_COLLAPSED_LIMIT
): LibraryTagOption[] {
  if (expanded || options.length <= limit) return options;
  return options.filter((tag, index) => index < limit || selectedTags.includes(tag.key));
}

export function libraryFavoriteCount(games: GameSummary[]): number {
  return games.filter((g) => g.favorite).length;
}

export function libraryPlayedCount(games: GameSummary[]): number {
  return games.filter((g) => g.last_played_at).length;
}

export function libraryCompletedCount(games: GameSummary[]): number {
  return games.filter((g) => g.status === "completed").length;
}

/** Returns the most recently played enabled games for the "continue" row. */
export function recentContinueGames(games: GameSummary[], limit = 3): GameSummary[] {
  return games
    .filter((g) => g.enabled && g.last_played_at)
    .sort((a, b) => (b.last_played_at || 0) - (a.last_played_at || 0))
    .slice(0, limit);
}

export function gameCardTags(game: GameSummary, limit = 3): LocalizedTag[] {
  return gameLocalizedTags(game).slice(0, limit);
}
