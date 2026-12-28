import type { LocationQuery } from "vue-router";

export type LibraryFilter = "all" | "favorite" | "played";
export type LibraryStatusFilter = "" | "want" | "playing" | "completed" | "dropped" | "none";
export type LibrarySort = "recent" | "name" | "favorite" | "saves" | "rating" | "playtime";

export interface LibraryQueryState {
  search: string;
  filter: LibraryFilter;
  status: LibraryStatusFilter;
  sort: LibrarySort;
  tag: string;
}

const FILTERS: LibraryFilter[] = ["all", "favorite", "played"];
const STATUS_FILTERS: LibraryStatusFilter[] = ["", "want", "playing", "completed", "dropped", "none"];
const SORTS: LibrarySort[] = ["recent", "name", "favorite", "saves", "rating", "playtime"];

export function libraryQueryText(query: LocationQuery, key: string): string {
  const value = query[key];
  if (typeof value === "string") return value;
  if (Array.isArray(value) && typeof value[0] === "string") return value[0];
  return "";
}

export function parseLibraryFilter(value: string): LibraryFilter {
  return (FILTERS as string[]).includes(value) ? (value as LibraryFilter) : "all";
}

export function parseLibraryStatus(value: string): LibraryStatusFilter {
  return (STATUS_FILTERS as string[]).includes(value) ? (value as LibraryStatusFilter) : "";
}

export function parseLibrarySort(value: string): LibrarySort {
  return (SORTS as string[]).includes(value) ? (value as LibrarySort) : "recent";
}

function libraryTagsQueryText(query: LocationQuery): string {
  const value = query.tag;
  if (typeof value === "string") return value;
  if (Array.isArray(value)) {
    return value.filter((item): item is string => typeof item === "string" && item !== "").join(",");
  }
  return "";
}

export function libraryStateFromQuery(query: LocationQuery): LibraryQueryState {
  return {
    search: libraryQueryText(query, "q"),
    filter: parseLibraryFilter(libraryQueryText(query, "filter")),
    status: parseLibraryStatus(libraryQueryText(query, "status")),
    sort: parseLibrarySort(libraryQueryText(query, "sort")),
    tag: libraryTagsQueryText(query),
  };
}

function normalizedQuery(query: LocationQuery): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(query)) {
    if (typeof value === "string" && value !== "") out[key] = value;
    else if (Array.isArray(value) && typeof value[0] === "string" && value[0] !== "") out[key] = value[0];
  }
  return out;
}

export function sameLibraryQuery(a: LocationQuery, b: LocationQuery): boolean {
  const left = normalizedQuery(a);
  const right = normalizedQuery(b);
  const leftKeys = Object.keys(left).sort();
  const rightKeys = Object.keys(right).sort();
  if (leftKeys.length !== rightKeys.length) return false;
  return leftKeys.every((key, index) => key === rightKeys[index] && left[key] === right[key]);
}

// queryFromLibraryState preserves unrelated query params while omitting
// default values so the library URL stays short and shareable.
export function queryFromLibraryState(current: LocationQuery, state: LibraryQueryState): LocationQuery {
  const query: LocationQuery = { ...current };
  const setOrDelete = (key: string, value: string, fallback: string) => {
    if (value && value !== fallback) query[key] = value;
    else delete query[key];
  };
  setOrDelete("q", state.search, "");
  setOrDelete("filter", state.filter, "all");
  setOrDelete("status", state.status, "");
  setOrDelete("sort", state.sort, "recent");
  setOrDelete("tag", state.tag, "");
  return query;
}
